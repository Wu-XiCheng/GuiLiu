package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// userAgent matters: some CDNs serve different (or no) content to Go's default.
const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ProbeResult is what a single HEAD/GET probe can learn about a URL.
type ProbeResult struct {
	FinalURL      string `json:"finalUrl"`
	FileName      string `json:"fileName"`
	Size          int64  `json:"size"`
	Ranges        bool   `json:"ranges"`
	ETag          string `json:"etag,omitempty"`
	LastModified  string `json:"lastModified,omitempty"`
	ContentType   string `json:"contentType,omitempty"`
	ContentLength int64  `json:"contentLength"`
}

// Probe negotiates with the server: HEAD first, then a one-byte ranged GET when
// the HEAD response leaves size or range support uncertain.
func Probe(ctx context.Context, client *http.Client, rawURL string) (*ProbeResult, error) {
	if p, err := probeHead(ctx, client, rawURL); err == nil && p.Size > 0 && p.Ranges {
		return p, nil
	}

	p, err := probeRange(ctx, client, rawURL)
	if err != nil {
		// A HEAD that at least gave us a size is still useful for a single-stream
		// download, so fall back to it before giving up.
		if hp, herr := probeHead(ctx, client, rawURL); herr == nil && hp.Size >= 0 {
			hp.Ranges = false
			return hp, nil
		}
		return nil, err
	}
	return p, nil
}

func newRequest(ctx context.Context, method, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	// We must see the real bytes; transparent gzip would corrupt Content-Length.
	req.Header.Set("Accept-Encoding", "identity")
	return req, nil
}

func probeHead(ctx context.Context, client *http.Client, rawURL string) (*ProbeResult, error) {
	req, err := newRequest(ctx, http.MethodHead, rawURL)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HEAD %s: HTTP %d", rawURL, resp.StatusCode)
	}
	p := &ProbeResult{
		FinalURL:      resp.Request.URL.String(),
		Size:          resp.ContentLength,
		Ranges:        strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes"),
		ETag:          resp.Header.Get("ETag"),
		LastModified:  resp.Header.Get("Last-Modified"),
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
	}
	if name, ok := parseContentDisposition(resp.Header.Get("Content-Disposition")); ok {
		p.FileName = name
	} else {
		p.FileName = fileNameFromURL(p.FinalURL)
	}
	return p, nil
}

func probeRange(ctx context.Context, client *http.Client, rawURL string) (*ProbeResult, error) {
	req, err := newRequest(ctx, http.MethodGet, rawURL)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))

	p := &ProbeResult{
		FinalURL:      resp.Request.URL.String(),
		Size:          resp.ContentLength,
		ETag:          resp.Header.Get("ETag"),
		LastModified:  resp.Header.Get("Last-Modified"),
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		p.Ranges = true
		if total := parseContentRangeTotal(resp.Header.Get("Content-Range")); total >= 0 {
			p.Size = total
		}
		// Content-Length of a 0-0 response is 1 and tells us nothing about total.
	case http.StatusOK:
		p.Ranges = false
	case http.StatusRequestedRangeNotSatisfiable:
		// Empty file: a range request has nothing to satisfy.
		p.Ranges = true
		p.Size = 0
	default:
		return nil, fmt.Errorf("GET %s: HTTP %d", rawURL, resp.StatusCode)
	}
	if name, ok := parseContentDisposition(resp.Header.Get("Content-Disposition")); ok {
		p.FileName = name
	} else {
		p.FileName = fileNameFromURL(p.FinalURL)
	}
	return p, nil
}

// parseContentRangeTotal parses the "/total" part of "bytes 0-0/12345".
func parseContentRangeTotal(v string) int64 {
	i := strings.LastIndexByte(v, '/')
	if i < 0 {
		return -1
	}
	s := strings.TrimSpace(v[i+1:])
	if s == "" || s == "*" {
		return -1
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// parseContentRange parses the start and end of "bytes 0-99/1000".
func parseContentRange(v string) (start, end int64, ok bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(strings.ToLower(v), "bytes ") {
		return 0, 0, false
	}
	v = strings.TrimSpace(v[len("bytes "):])
	rangePart, _, _ := strings.Cut(v, "/")
	a, b, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, false
	}
	s, err1 := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	e, err2 := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return s, e, true
}

// splitSegments divides [0, total) into n contiguous ranges.
// Small files use fewer connections: below 1 MiB per connection the extra
// handshakes cost more than they save.
func splitSegments(total int64, n int) []Segment {
	if total <= 0 {
		return []Segment{{Start: 0, End: -1, Done: 0}}
	}
	if n < 1 {
		n = 1
	}
	const minPerConn = 1 << 20
	if maxN := int(total / minPerConn); maxN < n {
		n = maxN
	}
	if n < 1 {
		n = 1
	}
	chunk := (total + int64(n) - 1) / int64(n)
	segs := make([]Segment, 0, n)
	for start := int64(0); start < total; start += chunk {
		end := start + chunk - 1
		if end >= total {
			end = total - 1
		}
		segs = append(segs, Segment{Start: start, End: end})
	}
	return segs
}

// resetSegments clears all runtime and persisted progress.
func resetSegments(segs []Segment) []Segment {
	for i := range segs {
		segs[i].Done = 0
	}
	return segs
}

// segmentsTotal sums the durable Done counters.
func segmentsTotal(segs []Segment) int64 {
	var sum int64
	for _, s := range segs {
		sum += s.Done
	}
	return sum
}

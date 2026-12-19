package download

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

type mirrorSource struct {
	url    string
	ranges bool
}

func validateMirrors(primary string, mirrors []string, digest string) ([]string, string, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if digest != "" && !validChecksum(digest) {
		return nil, "", errors.New("SHA-256 须为 64 位十六进制字符")
	}
	if len(mirrors) == 0 {
		return nil, digest, nil
	}
	if digest == "" || len(mirrors) > 7 {
		return nil, "", errors.New("镜像下载须提供 SHA-256，最多添加 7 个镜像")
	}
	out := make([]string, 0, len(mirrors))
	seen := map[string]bool{primary: true}
	for _, raw := range mirrors {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
			(u.Scheme != "https" && u.Scheme != "http") {
			return nil, "", errors.New("镜像须为有效的 HTTP(S) 文件地址")
		}
		key := u.String()
		if !seen[key] {
			out = append(out, key)
			seen[key] = true
		}
	}
	return out, digest, nil
}

func (j *Job) probeSources(ctx context.Context) (*ProbeResult, []mirrorSource, error) {
	if len(j.mirrors) == 0 {
		result, err := Probe(ctx, j.mgr.client, j.URL)
		return result, nil, err
	}
	addresses := append([]string{j.URL}, j.mirrors...)
	probes := make([]*ProbeResult, len(addresses))
	var wg sync.WaitGroup
	for i, address := range addresses {
		wg.Go(func() {
			p, err := Probe(ctx, j.mgr.client, address)
			if err == nil && p.Size >= 0 {
				probes[i] = p
			}
		})
	}
	wg.Wait()
	var reference *ProbeResult
	out := make([]mirrorSource, 0, len(probes))
	seen := make(map[string]bool)
	for index, p := range probes {
		if p == nil {
			continue
		}
		if reference == nil {
			reference = p
		}
		if p.Size != reference.Size || seen[p.FinalURL] {
			continue
		}
		seen[p.FinalURL] = true
		address := p.FinalURL
		if index == 0 && len(j.browserHeaders) > 0 {
			address = j.URL
		}
		out = append(out, mirrorSource{url: address, ranges: p.Ranges})
	}
	if reference == nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("所有下载源均不可用或无法确认文件大小")
	}
	// Preserve the primary URL's filename when a fallback is used.
	if probes[0] == nil {
		reference.FileName = fileNameFromURL(j.URL)
	}
	reference.Ranges = false
	for _, src := range out {
		reference.Ranges = reference.Ranges || src.ranges
	}
	return reference, out, nil
}

package download

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/http/httpguts"
	"guiliu/engine/internal/config"
)

// BrowserHeaders contains end-to-end headers needed to replay a GET.
// The downloader owns Range, encoding, connection and conditional headers.
type BrowserHeaders map[string]string

func ValidateBrowserHeaders(headers BrowserHeaders) (BrowserHeaders, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	clean := make(BrowserHeaders)
	size := 0
	for name, value := range headers {
		name = http.CanonicalHeaderKey(name)
		switch name {
		case "Accept", "Accept-Language", "Authorization", "Cookie", "Origin", "Referer", "User-Agent",
			"X-Requested-With", "X-Csrf-Token", "X-Xsrf-Token", "X-Api-Key", "X-Auth-Token", "X-Access-Token",
			"X-Session-Token", "X-Download-Token", "X-Authorization", "X-Signature", "X-Timestamp", "X-Client-Id",
			"Sec-Fetch-Dest", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-User":
		default:
			if !strings.HasPrefix(name, "Sec-Ch-Ua") {
				continue
			}
		}
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) || strings.ContainsAny(value, "\r\n") {
			return nil, errors.New("浏览器请求头格式无效")
		}
		if previous, ok := clean[name]; ok && previous != value {
			return nil, errors.New("浏览器请求头重复")
		}
		size += len(name) + len(value)
		if size > 32<<10 {
			return nil, errors.New("浏览器请求头过大")
		}
		clean[name] = value
	}
	return clean, nil
}

type browserContextKey struct{}

type browserSession struct {
	url     string
	headers BrowserHeaders
}

func browserURLKey(u *url.URL) string {
	return config.Origin(u) + u.RequestURI()
}

func withBrowserHeaders(ctx context.Context, rawURL string, headers BrowserHeaders) context.Context {
	u, err := url.Parse(rawURL)
	if len(headers) == 0 || err != nil {
		return ctx
	}
	return context.WithValue(ctx, browserContextKey{}, browserSession{url: browserURLKey(u), headers: headers})
}

func browserHeadersFor(req *http.Request) BrowserHeaders {
	session, ok := req.Context().Value(browserContextKey{}).(browserSession)
	if ok && req.Method == http.MethodGet && browserURLKey(req.URL) == session.url {
		return session.headers
	}
	return nil
}

func sealBrowserHeaders(headers BrowserHeaders) ([]byte, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(headers)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return config.ProtectBrowserSession(raw)
}

func openBrowserHeaders(sealed []byte) BrowserHeaders {
	if len(sealed) == 0 {
		return nil
	}
	raw, err := config.UnprotectBrowserSession(sealed)
	if err != nil {
		return nil
	}
	defer clear(raw)
	var headers BrowserHeaders
	if json.Unmarshal(raw, &headers) != nil {
		return nil
	}
	clean, _ := ValidateBrowserHeaders(headers)
	return clean
}

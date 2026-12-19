package config

import (
	"net/http"
	"net/url"
	"os"
	"strings"
)

// HTTPProxy is shared by downloads, HTTP trackers and web seeds. An explicit
// setting takes priority; otherwise honor environment and OS proxy settings.
func (s *Store) HTTPProxy(req *http.Request) (*url.URL, error) {
	s.mu.RLock()
	configured := strings.TrimSpace(s.cur.Proxy)
	s.mu.RUnlock()
	if configured != "" {
		if u, err := url.Parse(configured); err == nil && u.Host != "" {
			return u, nil
		}
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		if os.Getenv(name) != "" {
			return http.ProxyFromEnvironment(req)
		}
	}
	return systemHTTPProxy(req)
}

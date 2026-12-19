package download

import (
	"net/http"

	"guiliu/engine/internal/config"
)

type loginTransport struct {
	base     http.RoundTripper
	logins   *config.SiteLogins
	settings *config.Store
}

func (t loginTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Apply captured headers on the transport's copy, keeping them out of
	// requests the HTTP client constructs for redirects and other URLs.
	captured := browserHeadersFor(r)
	var agent string
	if t.settings != nil && r.Header.Get("User-Agent") == userAgent {
		agent = t.settings.UserAgent()
	}
	entry, hasLogin := t.logins.Get(r.URL)
	hasLogin = hasLogin && r.URL.Scheme == "https"
	if agent != "" || hasLogin || len(captured) > 0 {
		r = r.Clone(r.Context())
	}
	if hasLogin && captured["Cookie"] == "" && captured["Authorization"] == "" {
		if entry.Mode == "cookie" {
			r.Header.Set("Cookie", entry.Secret)
		} else {
			r.SetBasicAuth(entry.Username, entry.Secret)
		}
	}
	for name, value := range captured {
		r.Header.Set(name, value)
	}
	if agent != "" {
		r.Header.Set("User-Agent", agent)
	}
	return t.base.RoundTrip(r)
}

func (m *Manager) SiteLogins() (*config.SiteLogins, error) {
	return m.siteLogins, m.siteLoginsErr
}

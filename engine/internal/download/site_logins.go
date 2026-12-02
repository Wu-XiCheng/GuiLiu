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
	var agent string
	if t.settings != nil && r.Header.Get("User-Agent") == userAgent {
		agent = t.settings.UserAgent()
	}
	entry, hasLogin := t.logins.Get(r.URL)
	hasLogin = hasLogin && r.URL.Scheme == "https"
	if agent != "" || hasLogin {
		r = r.Clone(r.Context())
	}
	if agent != "" {
		r.Header.Set("User-Agent", agent)
	}
	if hasLogin {
		if entry.Mode == "cookie" {
			r.Header.Set("Cookie", entry.Secret)
		} else {
			r.SetBasicAuth(entry.Username, entry.Secret)
		}
	}
	return t.base.RoundTrip(r)
}

func (m *Manager) SiteLogins() (*config.SiteLogins, error) {
	return m.siteLogins, m.siteLoginsErr
}

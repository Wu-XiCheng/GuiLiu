package download

import (
	"net/http"

	"guiliu/engine/internal/config"
)

type loginTransport struct {
	base   http.RoundTripper
	logins *config.SiteLogins
}

func (t loginTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if entry, ok := t.logins.Get(r.URL); ok && r.URL.Scheme == "https" {
		r = r.Clone(r.Context())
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

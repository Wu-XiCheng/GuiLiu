package config

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type SiteLogin struct {
	Origin   string `json:"origin"`
	Mode     string `json:"mode"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret,omitempty"`
}

type SiteLogins struct {
	mu      sync.RWMutex
	path    string
	entries map[string]SiteLogin
}

// Browser sessions use the same Windows user-bound protection as site logins.
func ProtectBrowserSession(data []byte) ([]byte, error)   { return protectSiteLogins(data) }
func UnprotectBrowserSession(data []byte) ([]byte, error) { return unprotectSiteLogins(data) }

func OpenSiteLogins(dir string) (*SiteLogins, error) {
	store := &SiteLogins{path: filepath.Join(dir, "site-logins.dat"), entries: make(map[string]SiteLogin)}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	cleartext, err := unprotectSiteLogins(raw)
	if err != nil {
		return nil, err
	}
	defer clear(cleartext)
	if err := json.Unmarshal(cleartext, &store.entries); err != nil {
		return nil, err
	}
	if store.entries == nil {
		store.entries = make(map[string]SiteLogin)
	}
	return store, nil
}

// Origin keeps credentials tied to a protocol, host and port, including redirects.
func Origin(u *url.URL) string {
	host, port := strings.ToLower(u.Hostname()), u.Port()
	switch u.Scheme {
	case "https":
		if port == "443" {
			port = ""
		}
	case "http":
		if port == "80" {
			port = ""
		}
	case "ftps", "ftp":
		if port == "21" {
			port = ""
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func normalizeLoginOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "ftps") {
		return "", errors.New("登录站点须填写 HTTPS 或 FTPS 来源，例如 https://example.com")
	}
	return Origin(u), nil
}

func (s *SiteLogins) Get(u *url.URL) (SiteLogin, bool) {
	if s == nil {
		return SiteLogin{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.entries[Origin(u)]
	return entry, ok
}

func (s *SiteLogins) List() []SiteLogin {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]SiteLogin, 0, len(s.entries))
	for _, entry := range s.entries {
		entry.Secret = ""
		list = append(list, entry)
	}
	sort.Slice(list, func(i, k int) bool { return list[i].Origin < list[k].Origin })
	return list
}

func (s *SiteLogins) Save(entry SiteLogin) error {
	origin, err := normalizeLoginOrigin(entry.Origin)
	if err != nil {
		return err
	}
	entry.Origin = origin
	entry.Username = strings.TrimSpace(entry.Username)
	if entry.Secret == "" || len(entry.Secret) > 8192 || strings.ContainsAny(entry.Secret+entry.Username, "\r\n\x00") {
		return errors.New("请输入有效的密码或会话 Cookie")
	}
	switch {
	case entry.Mode == "cookie" && strings.HasPrefix(origin, "https://"):
		entry.Username = ""
	case entry.Mode == "password" && entry.Username != "" && len(entry.Username) <= 256 && !strings.Contains(entry.Username, ":"):
	default:
		return errors.New("请选择登录方式并填写用户名")
	}
	return s.update(origin, &entry)
}

func (s *SiteLogins) Remove(raw string) error {
	origin, err := normalizeLoginOrigin(raw)
	if err != nil {
		return err
	}
	return s.update(origin, nil)
}

func (s *SiteLogins) update(origin string, entry *SiteLogin) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, existed := s.entries[origin]
	if entry == nil {
		delete(s.entries, origin)
	} else {
		if !existed && len(s.entries) >= 64 {
			return errors.New("登录站点数量已达上限")
		}
		s.entries[origin] = *entry
	}
	if err := s.persistLocked(); err != nil {
		if existed {
			s.entries[origin] = previous
		} else {
			delete(s.entries, origin)
		}
		return err
	}
	return nil
}

func (s *SiteLogins) persistLocked() error {
	plain, err := json.Marshal(s.entries)
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := protectSiteLogins(plain)
	if err != nil {
		return err
	}
	// An empty sealed value represents session-only storage on other platforms.
	if len(sealed) == 0 {
		return nil
	}
	return writeFileAtomic(s.path, sealed)
}

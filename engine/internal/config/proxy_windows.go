//go:build windows

package config

import (
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func systemHTTPProxy(req *http.Request) (*url.URL, error) {
	host := strings.ToLower(req.URL.Hostname())
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		return nil, nil
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer key.Close()
	enabled, _, _ := key.GetIntegerValue("ProxyEnable")
	if enabled == 0 {
		return nil, nil
	}
	server, _, _ := key.GetStringValue("ProxyServer")
	if bypass, _, err := key.GetStringValue("ProxyOverride"); err == nil {
		for _, pattern := range strings.Split(strings.ToLower(bypass), ";") {
			pattern = strings.TrimSpace(pattern)
			matched, _ := path.Match(pattern, host)
			matchedPort, _ := path.Match(pattern, strings.ToLower(req.URL.Host))
			if matched || matchedPort || (pattern == "<local>" && !strings.Contains(host, ".")) {
				return nil, nil
			}
		}
	}
	if strings.Contains(server, "=") {
		selected := ""
		for _, entry := range strings.Split(server, ";") {
			scheme, value, ok := strings.Cut(entry, "=")
			if ok && strings.EqualFold(strings.TrimSpace(scheme), req.URL.Scheme) {
				selected = value
				break
			}
		}
		server = selected
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return nil, nil
	}
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}
	return url.Parse(server)
}

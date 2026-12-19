//go:build !windows

package config

import (
	"net/http"
	"net/url"
)

func systemHTTPProxy(*http.Request) (*url.URL, error) { return nil, nil }

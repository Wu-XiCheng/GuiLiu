//go:build !windows

package config

import "errors"

func protectSiteLogins([]byte) ([]byte, error) { return nil, nil }
func unprotectSiteLogins([]byte) ([]byte, error) {
	return nil, errors.New("protected site logins are available only on Windows")
}

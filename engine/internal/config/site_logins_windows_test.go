//go:build windows

package config

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestSiteLoginsUseCurrentUserDataProtection(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenSiteLogins(dir)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "test-secret-not-for-plaintext"
	if err := store.Save(SiteLogin{Origin: "https://example.com", Mode: "cookie", Secret: secret}); err != nil {
		t.Fatal(err)
	}
	sealed, err := os.ReadFile(filepath.Join(dir, "site-logins.dat"))
	if err != nil || bytes.Contains(sealed, []byte(secret)) {
		t.Fatalf("unsafe credentials file, err=%v", err)
	}
	loaded, err := OpenSiteLogins(dir)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := url.Parse("https://EXAMPLE.com:443/test")
	got, ok := loaded.Get(address)
	if !ok || got.Secret != secret || loaded.List()[0].Secret != "" {
		t.Fatal("protected credential did not round-trip")
	}
	if err := loaded.Remove("https://example.com"); err != nil {
		t.Fatal(err)
	}
	removed, err := OpenSiteLogins(dir)
	if err != nil || len(removed.List()) != 0 {
		t.Fatal("deleted credential was restored")
	}
}

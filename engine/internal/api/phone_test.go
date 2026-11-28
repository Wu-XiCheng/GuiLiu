package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
)

func TestPhonePairingAndScopedDownloads(t *testing.T) {
	s, local, mgr := newTestServer(t)
	t.Cleanup(s.Stop)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if _, err := s.settings.Update(func(c *config.Settings) {
		c.Remote = config.RemoteSettings{Enabled: true, LAN: true, Port: port, Secret: strings.Repeat("a", 64)}
	}); err != nil {
		ln.Close()
		t.Fatal(err)
	}
	s.serveRemote(ln)
	remote := fmt.Sprintf("http://127.0.0.1:%d/phone/", port)
	page, err := http.NewRequestWithContext(t.Context(), http.MethodGet, remote, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response := do(t, page); response.StatusCode != http.StatusOK {
		t.Fatalf("phone page: %d", response.StatusCode)
	}
	const code = "abcdefghijklmnopqrstuv"
	const expired = "abcdefghijklmnopqrstuw"
	s.phone.mu.Lock()
	s.phone.codes = map[[32]byte]time.Time{
		sha256.Sum256([]byte(code)):    time.Now().Add(time.Minute),
		sha256.Sum256([]byte(expired)): time.Now().Add(-time.Second),
	}
	s.phone.mu.Unlock()
	send := func(method, path, auth, body, origin string) *http.Response {
		t.Helper()
		r, err := http.NewRequest(method, remote+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		r.Header.Set("Origin", origin)
		return do(t, r)
	}
	const pair = "api/pair"
	const jobs = "api/jobs"
	body := func(c string) string { return fmt.Sprintf(`{"code":%q}`, c) }
	if r := send(http.MethodPost, pair, "", body(expired), ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired code: %d", r.StatusCode)
	}
	if r := send(http.MethodPost, pair, "", body(code), "http://other.example"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross origin claim: %d", r.StatusCode)
	}
	r := send(http.MethodPost, pair, "", body(code), "")
	var device struct{ Token string }
	if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&device) != nil || device.Token == "" {
		t.Fatalf("pairing: %d", r.StatusCode)
	}
	if r := send(http.MethodPost, pair, "", body(code), ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("accepted replay of pairing code: %d", r.StatusCode)
	}
	if r := send(http.MethodGet, jobs, strings.Repeat("a", 64), "", ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("accepted RPC key as a phone token: %d", r.StatusCode)
	}
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "phone.txt", time.Time{}, strings.NewReader("mobile download fixture"))
	}))
	t.Cleanup(files.Close)
	if _, err := mgr.CreatePlanned(files.URL+"/desktop.zip", "", "", 1, "", download.Plan{Later: true}); err != nil {
		t.Fatal(err)
	}
	r = send(http.MethodPost, jobs, device.Token, fmt.Sprintf(`{"url":%q}`, files.URL+"/phone.txt"), "")
	var created phoneJob
	if r.StatusCode != http.StatusCreated || json.NewDecoder(r.Body).Decode(&created) != nil {
		t.Fatalf("phone job creation: %d", r.StatusCode)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		r = send(http.MethodGet, jobs, device.Token, "", "")
		var items []phoneJob
		if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&items) != nil || len(items) != 1 || items[0].ID != created.ID {
			t.Fatalf("phone list not scoped to its submitted tasks: %d %+v", r.StatusCode, items)
		}
		if items[0].Status == download.StatusCompleted {
			break
		}
		if time.Now().After(end) || items[0].Status == download.StatusError {
			t.Fatal("phone download did not complete")
		}
	}
	if r := do(t, authed(t, http.MethodDelete, local.URL+"/api/phone/pair", "")); r.StatusCode != http.StatusNoContent {
		t.Fatalf("desktop revocation: %d", r.StatusCode)
	}
	if r := send(http.MethodGet, jobs, device.Token, "", ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked session can still list jobs: %d", r.StatusCode)
	}
}

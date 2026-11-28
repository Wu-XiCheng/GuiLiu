package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRemoteDownloadLifecycle(t *testing.T) {
	s, local, mgr := newTestServer(t)
	t.Cleanup(s.Stop)
	reserved, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	occupied := reserved.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = reserved.Close() })
	if got := do(t, authed(t, http.MethodPut, local.URL+"/api/remote", fmt.Sprintf(`{"enabled":true,"port":%d}`, occupied))); got.StatusCode != http.StatusConflict {
		t.Fatalf("occupied address: %d", got.StatusCode)
	}
	_ = reserved.Close()
	configure := func(enabled, rotate bool) remoteStatus {
		t.Helper()
		body := fmt.Sprintf(`{"enabled":%t,"port":%d,"rotate":%t}`, enabled, occupied, rotate)
		r := do(t, authed(t, http.MethodPut, local.URL+"/api/remote", body))
		var status remoteStatus
		if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&status) != nil {
			t.Fatalf("remote settings returned %d", r.StatusCode)
		}
		return status
	}
	remote := configure(true, false)
	if !remote.Running || len(remote.Secret) != 64 || len(remote.Endpoints) != 1 {
		t.Fatal("loopback listener or generated token missing")
	}
	call := func(method string, params ...any) rpcReply {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		r, err := http.Post(remote.Endpoints[0], "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var result rpcReply
		if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const payload = "Guiliu remote download fixture"
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "remote.bin", time.Time{}, strings.NewReader(payload))
	}))
	t.Cleanup(files.Close)
	uri := []string{files.URL + "/remote.bin"}
	if got := call("aria2.addUri", "token:"+testToken, uri); got.Error == nil || len(mgr.List()) != 0 {
		t.Fatal("local UI token unexpectedly accepted by RPC")
	}
	auth := "token:" + remote.Secret
	created := call("aria2.addUri", auth, uri, map[string]string{"pause": "true"})
	gid, ok := created.Result.(string)
	if created.Error != nil || !ok {
		t.Fatalf("add failed: %v", created.Error)
	}
	status := call("aria2.tellStatus", auth, gid, []string{"status"})
	if details, ok := status.Result.(map[string]any); !ok || details["status"] != "paused" || len(details) != 1 {
		t.Fatalf("unexpected task status: %v", status.Result)
	}
	newAuth := "token:" + configure(true, true).Secret
	if call("aria2.tellStatus", auth, gid).Error == nil || call("aria2.tellStatus", newAuth, gid).Error != nil {
		t.Fatal("secret rotation did not revoke the old token")
	}
	if result := call("aria2.unpause", newAuth, gid); result.Error != nil {
		t.Fatalf("unable to start remote download: %v", result.Error)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		job, _ := mgr.Get(gid)
		if remoteStatus := rpcStatus(job.Status); remoteStatus == "complete" {
			data, err := os.ReadFile(job.Path)
			if err != nil || string(data) != payload {
				t.Fatalf("wrong downloaded payload: %v", err)
			}
			break
		} else if remoteStatus == "error" || time.Now().After(deadline) {
			t.Fatalf("download did not complete: %s %s", job.Status, job.Error)
		}
	}
	rest := strings.TrimSuffix(remote.Endpoints[0], "/jsonrpc") + "/api/jobs"
	if r := do(t, authed(t, http.MethodGet, rest, "")); r.StatusCode != http.StatusNotFound {
		t.Fatalf("local control API leaked onto remote listener: %d", r.StatusCode)
	}
	if configure(false, false).Running {
		t.Fatal("disabling RPC left the listener running")
	}
	if r, err := http.Get(remote.Endpoints[0]); err == nil {
		r.Body.Close()
		t.Fatal("disabled port still responds")
	}
}

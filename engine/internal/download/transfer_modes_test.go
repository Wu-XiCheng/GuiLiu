package download

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"guiliu/engine/internal/config"
)

func TestMirrorsDistributeSegmentsAndVerifyChecksum(t *testing.T) {
	payload := makePayload(5 << 20)
	source := func(fail bool) (*httptest.Server, *atomic.Int64) {
		requests := &atomic.Int64{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "bytes")
			if r.Method == http.MethodGet {
				requests.Add(1)
				if fail {
					http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
					return
				}
			}
			http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
		}))
		t.Cleanup(server.Close)
		return server, requests
	}
	primary, p := source(false)
	mirror, b := source(false)
	failing, f := source(true)
	manager, dir := newTestManager(t)
	for _, test := range []struct {
		primary, backup, hash string
		want                  Status
	}{
		{primary.URL, mirror.URL, digest(payload), StatusCompleted},
		{failing.URL, mirror.URL, digest(payload), StatusCompleted},
		{primary.URL, mirror.URL, strings.Repeat("0", 64), StatusError},
	} {
		job, err := manager.CreatePlanned(test.primary+"/file.bin", dir, "", 4, "", Plan{
			Mirrors: []string{test.backup + "/file.bin"}, SHA256: test.hash,
		})
		if err != nil {
			t.Fatal(err)
		}
		done := waitStatus(t, manager, job.ID, test.want, 6*time.Second)
		if test.want == StatusError {
			if done.Checksum != "mismatch" {
				t.Fatalf("missing checksum failure: %+v", done)
			}
			continue
		}
		data, err := os.ReadFile(done.Path)
		if err != nil || !bytes.Equal(data, payload) || done.Checksum != "verified" {
			t.Fatalf("file verification failed: %+v, %v", done, err)
		}
	}
	if p.Load() == 0 || b.Load() == 0 || f.Load() == 0 {
		t.Fatal("expected segments to use all eligible sources")
	}
}

func TestMirrorFailoverKeepsPartialRange(t *testing.T) {
	payload := makePayload(1 << 20)
	const prefix = 64 << 10
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if r.Method == http.MethodHead {
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[:prefix])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(primary.Close)

	mirrorRange := make(chan string, 1)
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == http.MethodGet && r.Header.Get("Range") != "bytes=0-0" {
			select {
			case mirrorRange <- r.Header.Get("Range"):
			default:
			}
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
	}))
	t.Cleanup(backup.Close)

	manager, dir := newTestManager(t)
	view, err := manager.CreatePlanned(primary.URL+"/file.bin", dir, "", 1, "", Plan{
		Mirrors: []string{backup.URL + "/file.bin"}, SHA256: digest(payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, manager, view.ID, StatusCompleted, 5*time.Second)
	if done.Checksum != "verified" {
		t.Fatalf("checksum after failover: %q", done.Checksum)
	}
	select {
	case actual := <-mirrorRange:
		if want := fmt.Sprintf("bytes=%d-%d", prefix, len(payload)-1); actual != want {
			t.Fatalf("backup range = %q, want %q", actual, want)
		}
	default:
		t.Fatal("download did not reach the backup mirror")
	}
}

func TestOfflineMirrorRewritesLinksAndHonorsRobots(t *testing.T) {
	var privateRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><link rel="stylesheet" href="/style.css"><script>bad()</script></head><body onload="bad()"><a href="/about?x=1#there">about</a><a href="/private">private</a><a href="https://example.invalid/">external</a><img alt="photo" src="/photo.png"></body></html>`)
		case "/about":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<a id="there" href="/">Home</a>`)
		case "/style.css":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `body { background: url(/photo.png); }`)
		case "/photo.png":
			w.Header().Set("Content-Type", "image/png")
			fmt.Fprint(w, "test image")
		case "/private":
			privateRequests.Add(1)
			http.Error(w, "private", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	manager, dir := newTestManager(t)
	view, err := manager.CreateSite(server.URL, dir, "", Plan{}, SiteOptions{Depth: 2, MaxFiles: 10})
	if err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, manager, view.ID, StatusCompleted, 5*time.Second)
	if done.Site == nil || done.Site.Files != 4 || privateRequests.Load() != 0 {
		t.Fatalf("captured %+v, requested private page %d times", done.Site, privateRequests.Load())
	}
	root, err := os.ReadFile(done.Path)
	if err != nil {
		t.Fatal(err)
	}
	markup := string(root)
	reference := regexp.MustCompile(`href="([0-9a-f]+[.]html)#there"`).FindStringSubmatch(markup)
	if len(reference) != 2 || strings.Contains(markup, "<script") || strings.Contains(markup, "onload") ||
		strings.Contains(markup, "example.invalid") || !strings.Contains(markup, "Content-Security-Policy") {
		t.Fatalf("unexpected offline markup: %s", markup)
	}
	about, err := os.ReadFile(filepath.Join(filepath.Dir(done.Path), reference[1]))
	if err != nil || !strings.Contains(string(about), `href="index.html"`) {
		t.Fatalf("entry link did not resolve offline: %s, %v", about, err)
	}
	locals, err := filepath.Glob(filepath.Join(filepath.Dir(done.Path), "*.css"))
	if err != nil || len(locals) != 1 {
		t.Fatalf("stylesheets: %v, %v", locals, err)
	}
	css, err := os.ReadFile(locals[0])
	match := regexp.MustCompile(`url\("([0-9a-f]+[.]png)"\)`).FindSubmatch(css)
	if err != nil || len(match) != 2 {
		t.Fatalf("invalid offline CSS: %s, %v", css, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(done.Path), string(match[1]))); err != nil {
		t.Fatal(err)
	}
}

func ftpFixture(t *testing.T, payload []byte, updated *atomic.Bool, tlsConfig *tls.Config) (string, *atomic.Int64, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var handlers sync.WaitGroup
	stopFirst := make(chan struct{})
	resume := sync.OnceFunc(func() { close(stopFirst) })
	offsetSeen := &atomic.Int64{}
	started := &atomic.Bool{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			control, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() {
				defer control.Close()
				_ = control.SetDeadline(time.Now().Add(10 * time.Second))
				scanner := bufio.NewScanner(control)
				var data net.Listener
				defer func() {
					if data != nil {
						_ = data.Close()
					}
				}()
				offset := int64(0)
				send := func(response string) { fmt.Fprint(control, response+"\r\n") }
				send("220 test fixture")
				for scanner.Scan() {
					command, arg, _ := strings.Cut(scanner.Text(), " ")
					switch command {
					case "AUTH":
						if tlsConfig == nil || arg != "TLS" {
							send("502 unsupported")
							continue
						}
						send("234 Send TLS handshake")
						secured := tls.Server(control, tlsConfig)
						if err := secured.Handshake(); err != nil {
							return
						}
						control, scanner = secured, bufio.NewScanner(secured)
					case "PBSZ", "PROT":
						send("200 Protected")
					case "USER":
						send("331 use password")
					case "PASS":
						send("230 authenticated")
					case "FEAT":
						send("211-Features\r\n MDTM\r\n REST STREAM\r\n211 End")
					case "TYPE":
						send("200 binary")
					case "MDTM":
						if updated.Load() {
							send("213 20261202020000")
						} else {
							send("213 20261202010000")
						}
					case "SIZE":
						send(fmt.Sprintf("213 %d", len(payload)))
					case "REST":
						offset, _ = strconv.ParseInt(arg, 10, 64)
						offsetSeen.Store(offset)
						send("350 Restart accepted")
					case "EPSV":
						if data != nil {
							_ = data.Close()
						}
						data, err = net.Listen("tcp", "127.0.0.1:0")
						if err != nil {
							return
						}
						send(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", data.Addr().(*net.TCPAddr).Port))
					case "RETR":
						if data == nil || offset < 0 || offset > int64(len(payload)) {
							send("550 unavailable")
							continue
						}
						send("150 opening data")
						stream, err := data.Accept()
						if err != nil {
							return
						}
						if tlsConfig != nil {
							stream = tls.Server(stream, tlsConfig)
						}
						if tlsConfig == nil && !started.Swap(true) {
							_, _ = stream.Write(payload[:len(payload)/2])
							<-stopFirst
						} else {
							_, _ = io.Copy(stream, bytes.NewReader(payload[offset:]))
						}
						stream.Close()
						send("226 transfer complete")
					case "QUIT":
						send("221 goodbye")
						return
					default:
						send("502 unsupported")
					}
				}
			})
		}
	}()
	t.Cleanup(func() { resume(); listener.Close(); <-done; handlers.Wait() })
	return "ftp://" + listener.Addr().String() + "/fixture.bin", offsetSeen, resume
}

func TestFTPResumesUsingREST(t *testing.T) {
	for _, scenario := range []struct {
		name string
		stop Status
	}{
		{name: "paused", stop: StatusPaused},
		{name: "connection closes early", stop: StatusError},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			payload := makePayload(128 << 10)
			var updated atomic.Bool
			address, offset, resumeFixture := ftpFixture(t, payload, &updated, nil)
			manager, dir := newTestManager(t)
			job, err := manager.Create(address, dir, "", 8, "")
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				view, _ := manager.Get(job.ID)
				if view.Downloaded > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("FTP did not make progress: %+v", view)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if scenario.stop == StatusPaused {
				if err := manager.Pause(job.ID); err != nil {
					t.Fatal(err)
				}
			}
			resumeFixture()
			stopped := waitStatus(t, manager, job.ID, scenario.stop, 5*time.Second)
			if stopped.Downloaded <= 0 {
				t.Fatalf("FTP lost partial progress: %+v", stopped)
			}
			if err := manager.Resume(job.ID); err != nil {
				t.Fatal(err)
			}
			done := waitStatus(t, manager, job.ID, StatusCompleted, 5*time.Second)
			file, err := os.ReadFile(done.Path)
			if done.Kind != KindFTP || done.Connections != 1 || offset.Load() != stopped.Downloaded ||
				err != nil || !bytes.Equal(file, payload) {
				t.Fatalf("FTP resume incorrect: %+v, REST=%d, err=%v", done, offset.Load(), err)
			}
		})
	}
}

func TestExplicitFTPSUsesTLSForControlAndData(t *testing.T) {
	certificate := httptest.NewTLSServer(http.NotFoundHandler())
	defer certificate.Close()
	certs := x509.NewCertPool()
	certs.AddCert(certificate.Certificate())
	var updated atomic.Bool
	payload := makePayload(32 << 10)
	address, _, _ := ftpFixture(t, payload, &updated, certificate.TLS)
	target, err := ftpURL(strings.Replace(address, "ftp://", "ftps://", 1))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server, err := dialFTP(ctx, target, &tls.Config{ServerName: target.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: certs})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Quit()
	if err := server.Login("user", "test-only-password"); err != nil {
		t.Fatal(err)
	}
	body, err := server.Retr(target.Path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatal("FTPS returned incorrect data")
	}
}

func TestSiteLoginIsScopedOnRedirect(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credential forwarded to a new origin")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, secret, ok := r.BasicAuth()
		if !ok || user != "sample" || secret != "fake-password" {
			t.Error("expected scoped basic authentication")
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	t.Cleanup(first.Close)
	logins, err := config.OpenSiteLogins(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = logins.Save(config.SiteLogin{Origin: first.URL, Mode: "password", Username: "sample", Secret: "fake-password"})
	if err != nil {
		t.Fatal(err)
	}
	client := first.Client()
	client.Transport = loginTransport{base: client.Transport, logins: logins}
	response, err := client.Get(first.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent || logins.List()[0].Secret != "" {
		t.Fatalf("response=%s, listed credential includes secret=%v", response.Status, logins.List()[0].Secret != "")
	}
}

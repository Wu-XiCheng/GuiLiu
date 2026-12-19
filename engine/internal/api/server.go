// Package api exposes the local HTTP+SSE interface consumed by the Tauri shell.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
)

// Server is the loopback API served by the Go sidecar.
type Server struct {
	mgr        *download.Manager
	settings   *config.Store
	token      string
	version    string
	onShutdown func()

	srv *http.Server
	ln  net.Listener

	// ingest carries links posted by the browser extension to the SSE stream.
	ingest    chan ingestRequest
	ingestSrv *http.Server
	ingestLn  net.Listener
	// ingestErr records why the fixed extension port is not ours. A second
	// Guiliu instance (or a leftover engine) holding it used to fail silently:
	// the extension then posts to an engine no UI is listening to.
	mu            sync.Mutex
	ingestErr     error
	remoteMu      sync.Mutex
	remoteSrv     *http.Server
	remoteErr     string
	phone         phoneState
	releases      *releaseMonitor
	updates       updateState
	releaseCancel context.CancelFunc
}

// IngestPort is where the browser extension posts links. It is fixed because an
// extension cannot read the random API port.
const IngestPort = 17890

type ingestRequest struct {
	URL            string                             `json:"url,omitempty"`
	SourceURL      string                             `json:"sourceUrl,omitempty"`
	URLs           []string                           `json:"urls,omitempty"`
	FileName       string                             `json:"fileName,omitempty"`
	MediaURLs      []string                           `json:"mediaUrls,omitempty"`
	RequestHeaders map[string]download.BrowserHeaders `json:"requestHeaders,omitempty"`
	ExpectedSize   int64                              `json:"expectedSize,omitempty"`
	ExpectedType   string                             `json:"expectedType,omitempty"`
}

// New creates the API server. token authenticates every request.
func New(mgr *download.Manager, settings *config.Store, token, version string, onShutdown func()) *Server {
	var releases *releaseMonitor
	if settings != nil {
		releases = newReleaseMonitor(settings.DataDir())
	}
	return &Server{
		mgr:        mgr,
		settings:   settings,
		token:      token,
		version:    version,
		onShutdown: onShutdown,
		ingest:     make(chan ingestRequest, 16),
		releases:   releases,
	}
}

// Start listens on a random loopback port and returns it.
func (s *Server) Start() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	s.ln = ln
	s.srv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if s.releases != nil {
		releaseCtx, cancel := context.WithCancel(context.Background())
		s.releaseCancel = cancel
		go s.releases.run(releaseCtx)
	}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("guiliu: api server: %v", err)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// Stop shuts the listener down gracefully.
func (s *Server) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.releaseCancel != nil {
		s.releaseCancel()
	}
	s.remoteMu.Lock()
	if s.remoteSrv != nil {
		_ = s.remoteSrv.Close()
		s.remoteSrv = nil
	}
	s.remoteMu.Unlock()
	if s.ingestSrv != nil {
		_ = s.ingestSrv.Shutdown(ctx)
	}
	if s.srv == nil {
		return
	}
	_ = s.srv.Shutdown(ctx)
}

// StartIngest listens on the fixed extension port. A port already in use is a
// normal condition (the browser dialog already handles links), so callers may
// log the error and carry on.
func (s *Server) StartIngest(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		s.mu.Lock()
		s.ingestErr = err
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	s.ingestErr = nil
	s.mu.Unlock()
	s.ingestLn = ln
	s.ingestSrv = &http.Server{
		Handler:           s.ingestRoutes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := s.ingestSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("guiliu: ingest server: %v", err)
		}
	}()
	return nil
}

// ingestRoutes is a separate mux on purpose: this listener takes no token, so
// it must expose nothing but the ingest endpoint.
func (s *Server) ingestRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ingest", s.ingestLink)
	mux.HandleFunc("/ingest/check", s.ingestLink)
	mux.HandleFunc("/ingest/health", s.ingestHealth)
	return mux
}

func (s *Server) ingestHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"app": "guiliu", "version": s.version})
}

func (s *Server) ingestLink(w http.ResponseWriter, r *http.Request) {
	// The extension cannot know the API token, so the origin check is the gate
	// that keeps arbitrary web pages from queueing downloads: a page always
	// sends its own origin, an extension sends chrome-extension://<id>.
	origin := r.Header.Get("Origin")
	if origin != "" && !strings.HasPrefix(origin, "chrome-extension://") && !strings.HasPrefix(origin, "moz-extension://") {
		writeErr(w, http.StatusForbidden, "only browser extensions may post links")
		return
	}
	if origin != "" {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
		h.Set("Access-Control-Allow-Headers", "Content-Type")
		h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		h.Set("Access-Control-Max-Age", "600")
		// An extension page is a secure context, so Chrome sends a Private
		// Network Access preflight before it will talk to 127.0.0.1.
		h.Set("Access-Control-Allow-Private-Network", "true")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	var in ingestRequest
	if err := decodeJSONLimit(w, r, &in, 2<<20); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	in.SourceURL = strings.TrimSpace(in.SourceURL)
	if len(in.URLs) > 50 || (len(in.URLs) > 0 && in.URL != "") || (len(in.URLs) == 0 && !validIngestURL(in.URL)) {
		writeErr(w, http.StatusBadRequest, "send a single HTTP(S) link or at most 50 HTTP(S) links")
		return
	}
	if in.SourceURL != "" && (in.URL == "" || !validIngestURL(in.SourceURL)) {
		writeErr(w, http.StatusBadRequest, "invalid download source")
		return
	}
	for index, raw := range in.URLs {
		in.URLs[index] = strings.TrimSpace(raw)
		if !validIngestURL(in.URLs[index]) {
			writeErr(w, http.StatusBadRequest, "only HTTP(S) links are accepted")
			return
		}
	}
	if len(in.RequestHeaders) > 50 {
		writeErr(w, http.StatusBadRequest, "too many browser request contexts")
		return
	}
	for raw, headers := range in.RequestHeaders {
		if raw != in.URL && !slices.Contains(in.URLs, raw) {
			writeErr(w, http.StatusBadRequest, "request headers must belong to this capture")
			return
		}
		clean, err := download.ValidateBrowserHeaders(headers)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		in.RequestHeaders[raw] = clean
	}
	if len(in.MediaURLs) > 50 {
		writeErr(w, http.StatusBadRequest, "too many media links")
		return
	}
	for _, media := range in.MediaURLs {
		if !validIngestURL(media) || (media != in.URL && !slices.Contains(in.URLs, media)) {
			writeErr(w, http.StatusBadRequest, "media link must belong to this capture")
			return
		}
	}
	in.FileName = strings.TrimSpace(in.FileName)
	if len(in.FileName) > 1024 || strings.ContainsAny(in.FileName, "/\\\r\n\x00") {
		writeErr(w, http.StatusBadRequest, "invalid file name")
		return
	}
	if r.URL.Path == "/ingest/check" {
		if in.URL == "" {
			writeErr(w, http.StatusBadRequest, "verify one HTTP(S) link")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
		defer cancel()
		probe, err := s.mgr.ProbeBrowser(ctx, in.URL, in.RequestHeaders[in.URL])
		if err != nil {
			writeErr(w, http.StatusBadGateway, "could not replay browser download")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(strings.SplitN(probe.ContentType, ";", 2)[0]))
		expected := strings.ToLower(strings.TrimSpace(strings.SplitN(in.ExpectedType, ";", 2)[0]))
		html := kind == "text/html" || kind == "application/xhtml+xml"
		if (in.ExpectedSize > 0 && probe.Size >= 0 && probe.Size != in.ExpectedSize) ||
			(html && expected != "" && expected != kind) {
			writeErr(w, http.StatusBadGateway, "browser download response differs")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	select {
	case s.ingest <- in:
		w.WriteHeader(http.StatusAccepted)
	default:
		writeErr(w, http.StatusTooManyRequests, "the app is busy; try again in a moment")
	}
}

func validIngestURL(raw string) bool {
	link, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && !strings.ContainsAny(raw, " \r\n\t") && link.Hostname() != "" && link.User == nil && (link.Scheme == "http" || link.Scheme == "https")
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/phone/pair", s.issuePhonePair)
	mux.HandleFunc("DELETE /api/phone/pair", s.forgetPhones)
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("GET /api/site-logins", s.siteLogins)
	mux.HandleFunc("PUT /api/site-logins", s.siteLogins)
	mux.HandleFunc("DELETE /api/site-logins", s.siteLogins)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("GET /api/trackers/{source}", s.loadTrackers)
	mux.HandleFunc("GET /api/bt/network", s.btNetwork)
	mux.HandleFunc("POST /api/bt/preview", s.previewTorrent)
	mux.HandleFunc("GET /api/media/tools", s.mediaTools)
	mux.HandleFunc("GET /api/remote", s.getRemote)
	mux.HandleFunc("PUT /api/remote", s.putRemote)
	mux.HandleFunc("POST /api/queue/{action}", s.queueAction)
	mux.HandleFunc("POST /api/download-queues", s.saveDownloadQueue)
	mux.HandleFunc("PUT /api/download-queues/{id}", s.saveDownloadQueue)
	mux.HandleFunc("PUT /api/download-queues/{id}/pause", s.setDownloadQueuePaused)
	mux.HandleFunc("DELETE /api/download-queues/{id}", s.deleteDownloadQueue)
	mux.HandleFunc("GET /api/jobs", s.listJobs)
	mux.HandleFunc("POST /api/jobs", s.createJob)
	mux.HandleFunc("GET /api/jobs/{id}", s.getJob)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.removeJob)
	mux.HandleFunc("POST /api/jobs/{id}/{action}", s.jobAction)
	mux.HandleFunc("PUT /api/jobs/{id}/priority", s.setPriority)
	mux.HandleFunc("PUT /api/jobs/{id}/queue", s.moveJobToQueue)
	mux.HandleFunc("PUT /api/jobs/{id}/url", s.replaceJobURL)
	mux.HandleFunc("PUT /api/jobs/{id}/trackers", s.setTrackers)
	mux.HandleFunc("PUT /api/jobs/{id}/seeding", s.setTorrentSeeding)
	mux.HandleFunc("GET /api/jobs/{id}/torrent-files", s.torrentFiles)
	mux.HandleFunc("PUT /api/jobs/{id}/torrent-files", s.selectTorrentFiles)
	mux.HandleFunc("PUT /api/jobs/order", s.setOrder)
	mux.HandleFunc("POST /api/probe", s.probe)
	mux.HandleFunc("POST /api/zip/preview", s.previewZIP)
	mux.HandleFunc("POST /api/zip/jobs", s.createZIPJobs)
	mux.HandleFunc("POST /api/collections/jobs", s.createCollection)
	mux.HandleFunc("POST /api/jobs/{id}/locate", s.locateJobFile)
	mux.HandleFunc("POST /api/jobs/{id}/fingerprint", s.indexJobFile)
	mux.HandleFunc("PUT /api/jobs/{id}/location", s.relinkJobFile)
	mux.HandleFunc("GET /api/releases", s.listReleases)
	mux.HandleFunc("GET /api/updates", s.checkUpdate)
	mux.HandleFunc("POST /api/updates/download", s.downloadUpdate)
	mux.HandleFunc("PUT /api/releases", s.putRelease)
	mux.HandleFunc("POST /api/releases/refresh", s.refreshReleases)
	mux.HandleFunc("DELETE /api/releases/{owner}/{repo}", s.deleteRelease)
	mux.HandleFunc("POST /api/releases/{owner}/{repo}/{action}", s.releaseAction)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/power/cancel", s.cancelPower)
	mux.HandleFunc("POST /api/shutdown", s.shutdown)
	return s.withAuth(mux)
}

// withAuth accepts the token from a header (fetch) or a query parameter
// (EventSource cannot set headers). It also answers CORS preflights for the
// Tauri webview origins only.
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); allowedOrigin(origin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Allow-Headers", "Content-Type, X-Guiliu-Token, Authorization")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		got := r.Header.Get("X-Guiliu-Token")
		if got == "" {
			got = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if got == "" {
			got = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "invalid token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowedOrigin lists the webview origins the UI can run under.
func allowedOrigin(origin string) bool {
	switch origin {
	case "tauri://localhost", "https://tauri.localhost", "http://tauri.localhost":
		return true
	case "http://localhost:1420", "http://127.0.0.1:1420":
		return true
	}
	return false
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	ingestErr := s.ingestErr
	s.mu.Unlock()
	body := map[string]any{"ok": true, "version": s.version, "ingestPort": IngestPort, "ingestReady": ingestErr == nil}
	if ingestErr != nil {
		body["ingestError"] = ingestErr.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settings.Get())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		config.Settings
		UserAgent *string `json:"userAgent"`
	}
	if err := decodeJSONLimit(w, r, &input, 512<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	in := input.Settings
	if input.UserAgent != nil && !config.ValidUserAgent(*input.UserAgent) {
		writeErr(w, http.StatusBadRequest, "User-Agent 不能包含控制字符")
		return
	}
	if !in.QueueWindow.Valid() {
		writeErr(w, http.StatusBadRequest, "队列时段需要两个不同的有效时间")
		return
	}
	if in.BTNetwork != nil && in.BTNetwork.Port != 0 && (in.BTNetwork.Port < 1024 || in.BTNetwork.Port > 65535) {
		writeErr(w, http.StatusBadRequest, "BT 监听端口须为 0 或 1024–65535")
		return
	}
	trackers, err := config.Trackers(in.TorrentTrackers)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hasTrackers := in.TorrentTrackers != nil
	presets, err := config.ValidatePresets(in.DownloadPresets)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.settings.Update(func(cur *config.Settings) {
		in.UserAgent = cur.UserAgent
		if input.UserAgent != nil {
			in.UserAgent = *input.UserAgent
		}
		in.QueuePaused = cur.QueuePaused
		in.DownloadQueues = cur.DownloadQueues
		in.Remote = cur.Remote
		if in.BTNetwork == nil {
			in.BTNetwork = cur.BTNetwork
		}
		if hasTrackers {
			in.TorrentTrackers = trackers
		} else {
			in.TorrentTrackers = cur.TorrentTrackers
		}
		if in.DownloadPresets == nil {
			in.DownloadPresets = cur.DownloadPresets
		} else {
			in.DownloadPresets = presets
		}
		*cur = in
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The concurrency cap and the bandwidth ceiling take effect immediately.
	s.mgr.ApplySettings()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) queueAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action == "pause-all" {
		s.mgr.PauseAll()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if action != "pause" && action != "start" {
		writeErr(w, http.StatusNotFound, "unknown queue action")
		return
	}
	out, err := s.settings.Update(func(cur *config.Settings) { cur.QueuePaused = action == "pause" })
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mgr.ApplySettings()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.List())
}

func (s *Server) replaceJobURL(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL            string                  `json:"url"`
		Continue       bool                    `json:"continue"`
		BrowserHeaders download.BrowserHeaders `json:"browserHeaders,omitempty"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.mgr.ReplaceBrowserURL(r.Context(), r.PathValue("id"), in.URL, in.Continue, in.BrowserHeaders)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

type createJobReq struct {
	download.Plan
	Site        download.SiteOptions `json:"site"`
	URL         string               `json:"url"`
	SourceURL   string               `json:"sourceUrl,omitempty"`
	Dir         string               `json:"dir"`
	FileName    string               `json:"fileName"`
	Connections int                  `json:"connections"`
	Priority    string               `json:"priority"`
	// Kind is "http" (default) or "torrent". Torrent jobs carry either a magnet
	// link in URL/Magnet or a base64 .torrent in SeedFile.
	Kind     string `json:"kind"`
	Magnet   string `json:"magnet"`
	SeedFile string `json:"seedFile"`
	SeedName string `json:"seedName"`
	// Peers is an optional list of host:port endpoints to dial directly, for
	// swarms whose tracker and DHT are unreachable.
	Peers        []string `json:"peers"`
	Trackers     []string `json:"trackers"`
	PublicMagnet bool     `json:"publicMagnet"`
	Files        []int    `json:"files"`
	SelectFiles  bool     `json:"selectFiles"`
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	var in createJobReq
	if err := decodeJSONLimit(w, r, &in, 3<<20); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Later && in.StartAt != nil {
		writeErr(w, http.StatusBadRequest, "稍后下载和定时开始只能选一项")
		return
	}
	if in.QueueID != "" && !s.settings.Get().HasQueue(in.QueueID) {
		writeErr(w, http.StatusBadRequest, download.ErrQueueNotFound.Error())
		return
	}

	if in.Kind == download.KindSite {
		view, err := s.mgr.CreateSite(in.URL, in.Dir, in.Priority, in.Plan, in.Site)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, view)
		return
	}
	if in.Kind == "torrent" || strings.HasPrefix(strings.TrimSpace(in.URL), "magnet:?") || in.SeedFile != "" {
		var seed []byte
		if in.SeedFile != "" {
			raw, err := base64.StdEncoding.DecodeString(in.SeedFile)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "seedFile is not valid base64")
				return
			}
			seed = raw
		}
		magnet := strings.TrimSpace(in.Magnet)
		if magnet == "" {
			magnet = strings.TrimSpace(in.URL)
		}
		view, err := s.mgr.CreatePlannedTorrent(magnet, seed, in.SeedName, in.Priority, in.Peers, in.Plan, download.TorrentOptions{
			Trackers: in.Trackers, PublicMagnet: in.PublicMagnet, Files: in.Files, SelectFiles: in.SelectFiles,
		})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, view)
		return
	}
	if in.Kind == download.KindMedia || download.MediaURL(strings.TrimSpace(in.URL)) {
		view, err := s.mgr.CreateMedia(in.URL, in.Dir, in.FileName, in.Priority, in.Plan)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, view)
		return
	}

	if in.SourceURL != "" && !validIngestURL(in.SourceURL) {
		writeErr(w, http.StatusBadRequest, "无效的来源地址")
		return
	}
	view, err := s.mgr.CreateHTTP(in.URL, in.SourceURL, in.Dir, in.FileName, in.Connections, in.Priority, in.Plan)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

type priorityReq struct {
	Priority string `json:"priority"`
}

func (s *Server) setPriority(w http.ResponseWriter, r *http.Request) {
	var in priorityReq
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.mgr.SetPriority(r.PathValue("id"), in.Priority)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) setOrder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.mgr.SetOrder(in.IDs); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.List())
}

func (s *Server) cancelPower(w http.ResponseWriter, _ *http.Request) {
	if !s.mgr.CancelPower() {
		writeErr(w, http.StatusConflict, "nothing is scheduled")
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.PowerState())
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	view, ok := s.mgr.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) removeJob(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.Remove(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) jobAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var err error
	switch r.PathValue("action") {
	case "pause":
		err = s.mgr.Pause(id)
	case "resume", "retry":
		err = s.mgr.Resume(id)
	case "cancel":
		err = s.mgr.Cancel(id)
	case "reveal":
		err = s.mgr.Reveal(id)
	case "open":
		err = s.mgr.Open(id)
	default:
		writeErr(w, http.StatusNotFound, "unknown action")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	view, ok := s.mgr.Get(id)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) probe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL            string                  `json:"url"`
		BrowserHeaders download.BrowserHeaders `json:"browserHeaders,omitempty"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.mgr.ProbeBrowser(r.Context(), in.URL, in.BrowserHeaders)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// events streams the full job list as SSE after every state change.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func() bool {
		data, err := json.Marshal(s.mgr.List())
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: jobs\ndata: %s\n\n", data); err != nil {
			return false
		}
		// The pending shutdown/sleep travels with every snapshot: it is tiny,
		// and resending it keeps late-joining windows correct without state.
		if pw, err := json.Marshal(s.mgr.PowerState()); err == nil {
			if _, err := fmt.Fprintf(w, "event: power\ndata: %s\n\n", pw); err != nil {
				return false
			}
		}
		fl.Flush()
		return true
	}
	if !send() {
		return
	}
	ch, unsub := s.mgr.Subscribe()
	defer unsub()
	hb := time.NewTicker(15 * time.Second)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			if !send() {
				return
			}
		case link := <-s.ingest:
			data, err := json.Marshal(link)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: ingest\ndata: %s\n\n", data); err != nil {
				return
			}
			fl.Flush()
		case <-hb.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func (s *Server) shutdown(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusAccepted)
	if s.onShutdown != nil {
		go s.onShutdown()
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeJSONLimit(w, r, dst, 64<<10)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

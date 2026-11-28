package api

import (
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"guiliu/engine/internal/download"

	qrcode "github.com/skip2/go-qrcode"
)

//go:embed phone
var phoneAssets embed.FS

const (
	pairingDuration = 5 * time.Minute
	phoneDuration   = 24 * time.Hour
	maxPhoneJobs    = 64
)

type phoneSession struct {
	expires time.Time
	jobIDs  []string
}

type phoneState struct {
	mu       sync.Mutex
	codes    map[[32]byte]time.Time
	sessions map[[32]byte]*phoneSession
}

func (p *phoneState) expire(now time.Time) {
	for key, until := range p.codes {
		if !now.Before(until) {
			delete(p.codes, key)
		}
	}
	for key, device := range p.sessions {
		if !now.Before(device.expires) {
			delete(p.sessions, key)
		}
	}
}

func (p *phoneState) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes = nil
	p.sessions = nil
}

func phoneToken(size int) (string, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) issuePhonePair(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请选择局域网连接地址")
		return
	}
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	remote := s.remoteStatus()
	if !remote.LAN || !remote.Running {
		writeErr(w, http.StatusConflict, "请先启用远程服务和局域网连接")
		return
	}
	allowed := false
	for _, address := range remote.Endpoints {
		if address == in.Endpoint && !strings.HasPrefix(address, "http://127.") {
			allowed = true
			break
		}
	}
	if !allowed {
		writeErr(w, http.StatusBadRequest, "请选择手机可访问的局域网地址")
		return
	}
	code, err := phoneToken(16)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法生成配对码")
		return
	}
	address := strings.TrimSuffix(in.Endpoint, "/jsonrpc") + "/phone/"
	link := address + "#pair=" + code
	png, err := qrcode.Encode(link, qrcode.Medium, 240)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法生成二维码")
		return
	}
	p := &s.phone
	p.mu.Lock()
	defer p.mu.Unlock()
	// The most recently displayed QR replaces any unclaimed code.
	p.codes = map[[32]byte]time.Time{sha256.Sum256([]byte(code)): time.Now().Add(pairingDuration)}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"url": link, "address": address, "png": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		"expiresIn": int(pairingDuration.Seconds()),
	})
}

func (s *Server) forgetPhones(w http.ResponseWriter, _ *http.Request) {
	s.phone.clear()
	w.WriteHeader(http.StatusNoContent)
}

func localPhoneIP(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	if err != nil || ip == nil {
		return false
	}
	v4 := ip.To4()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		(v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127)
}

func (s *Server) allowPhone(w http.ResponseWriter, r *http.Request) bool {
	remote := s.settings.Get().Remote
	if !remote.Enabled || !remote.LAN || !localPhoneIP(r.RemoteAddr) {
		writeErr(w, http.StatusForbidden, "手机投递只接受已启用的局域网连接")
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		writeErr(w, http.StatusForbidden, "不允许跨站手机投递")
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'")
	return true
}

func (s *Server) phoneAsset(name, mime string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowPhone(w, r) {
			return
		}
		data, err := phoneAssets.ReadFile("phone/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mime)
		_, _ = w.Write(data)
	}
}

func (s *Server) claimPhonePair(w http.ResponseWriter, r *http.Request) {
	if !s.allowPhone(w, r) {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := decodeJSONLimit(w, r, &in, 1024); err != nil || len(in.Code) != 22 {
		writeErr(w, http.StatusBadRequest, "配对码格式无效")
		return
	}
	token, err := phoneToken(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法生成手机会话")
		return
	}
	p := &s.phone
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.expire(now)
	code := sha256.Sum256([]byte(in.Code))
	if _, ok := p.codes[code]; !ok {
		writeErr(w, http.StatusUnauthorized, "配对码已失效，请在电脑上生成新码")
		return
	}
	if len(p.sessions) >= 16 {
		writeErr(w, http.StatusTooManyRequests, "会话已满，请在电脑上撤销旧会话")
		return
	}
	delete(p.codes, code)
	if p.sessions == nil {
		p.sessions = make(map[[32]byte]*phoneSession)
	}
	p.sessions[sha256.Sum256([]byte(token))] = &phoneSession{expires: now.Add(phoneDuration)}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) phoneJobs(w http.ResponseWriter, r *http.Request) {
	if !s.allowPhone(w, r) {
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 {
		writeErr(w, http.StatusUnauthorized, "请先扫描电脑上的配对码")
		return
	}
	p := &s.phone
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expire(time.Now())
	device := p.sessions[sha256.Sum256([]byte(token))]
	if device == nil {
		writeErr(w, http.StatusUnauthorized, "手机会话已失效，请重新配对")
		return
	}
	if r.Method == http.MethodDelete {
		delete(p.sessions, sha256.Sum256([]byte(token)))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet {
		out := make([]phoneJob, 0, len(device.jobIDs))
		for _, id := range device.jobIDs {
			if job, ok := s.mgr.Get(id); ok {
				out = append(out, viewPhoneJob(job))
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := decodeJSONLimit(w, r, &in, 24<<10); err != nil {
		writeErr(w, http.StatusBadRequest, "请输入一个下载链接")
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	var job download.JobView
	var err error
	switch {
	case strings.HasPrefix(in.URL, "magnet:?") && len(in.URL) <= 16384 && !strings.ContainsAny(in.URL, "\r\n\t "):
		job, err = s.mgr.CreateTorrent(in.URL, nil, "", "", nil)
	case validIngestURL(in.URL) && download.MediaURL(in.URL):
		job, err = s.mgr.CreateMedia(in.URL, "", "", "", download.Plan{})
	case validIngestURL(in.URL):
		job, err = s.mgr.Create(in.URL, "", "", 0, "")
	default:
		writeErr(w, http.StatusBadRequest, "请输入 HTTP(S) 下载链接或磁力链接")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	device.jobIDs = append([]string{job.ID}, device.jobIDs...)
	if len(device.jobIDs) > maxPhoneJobs {
		device.jobIDs = device.jobIDs[:maxPhoneJobs]
	}
	writeJSON(w, http.StatusCreated, viewPhoneJob(job))
}

type phoneJob struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Status     download.Status `json:"status"`
	Downloaded int64           `json:"downloaded"`
	Total      int64           `json:"total"`
	Speed      int64           `json:"speed"`
	Checksum   string          `json:"checksum,omitempty"`
}

func viewPhoneJob(job download.JobView) phoneJob {
	name := job.FileName
	if name == "" {
		name = "等待获取文件名"
	}
	return phoneJob{
		ID: job.ID, Name: name, Status: job.Status, Downloaded: job.Downloaded,
		Total: job.TotalSize, Speed: job.Speed, Checksum: job.Checksum,
	}
}

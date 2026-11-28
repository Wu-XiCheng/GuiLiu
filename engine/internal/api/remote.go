package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"

	"guiliu/engine/internal/config"
)

type remoteRequest struct {
	Enabled bool `json:"enabled"`
	LAN     bool `json:"lan"`
	Port    int  `json:"port"`
	Rotate  bool `json:"rotate"`
}

func (s *Server) StartRemote() error {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	settings := s.settings.Get().Remote
	if !settings.Enabled {
		return nil
	}
	if len(settings.Secret) < 32 {
		s.remoteErr = "请重新生成远程密钥"
		return errors.New(s.remoteErr)
	}
	ln, err := net.Listen("tcp4", remoteAddress(settings))
	if err != nil {
		s.remoteErr = "无法监听远程端口：" + err.Error()
		return err
	}
	s.serveRemote(ln)
	return nil
}

func remoteAddress(c config.RemoteSettings) string {
	host := "127.0.0.1"
	if c.LAN {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, strconv.Itoa(c.Port))
}

func (s *Server) serveRemote(ln net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /jsonrpc", s.serveRPC)
	mux.HandleFunc("GET /phone/{$}", s.phoneAsset("index.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /phone/phone.js", s.phoneAsset("phone.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /phone/phone.css", s.phoneAsset("phone.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /phone/guiliu-share.apk", s.phoneAsset("guiliu-share.apk", "application/vnd.android.package-archive"))
	mux.HandleFunc("POST /phone/api/pair", s.claimPhonePair)
	mux.HandleFunc("GET /phone/api/jobs", s.phoneJobs)
	mux.HandleFunc("POST /phone/api/jobs", s.phoneJobs)
	mux.HandleFunc("DELETE /phone/api/session", s.phoneJobs)
	srv := &http.Server{Addr: ln.Addr().String(), Handler: mux,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	s.remoteSrv = srv
	s.remoteErr = ""
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("guiliu: remote server: %v", err)
			s.remoteMu.Lock()
			if s.remoteSrv == srv {
				s.remoteSrv = nil
				s.remoteErr = err.Error()
			}
			s.remoteMu.Unlock()
		}
	}()
}

type remoteStatus struct {
	config.RemoteSettings
	Running   bool     `json:"running"`
	Endpoints []string `json:"endpoints"`
	Error     string   `json:"error,omitempty"`
}

func (s *Server) remoteStatus() remoteStatus {
	settings := s.settings.Get().Remote
	out := remoteStatus{RemoteSettings: settings, Running: s.remoteSrv != nil, Error: s.remoteErr}
	if out.Running {
		out.Endpoints = []string{fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", settings.Port)}
		if settings.LAN {
			addresses, _ := net.InterfaceAddrs()
			for _, addr := range addresses {
				ip, _, _ := net.ParseCIDR(addr.String())
				if ip.To4() != nil && !ip.IsLoopback() && ip.IsGlobalUnicast() {
					out.Endpoints = append(out.Endpoints, fmt.Sprintf("http://%s:%d/jsonrpc", ip, settings.Port))
				}
			}
		}
	}
	return out
}

func (s *Server) getRemote(w http.ResponseWriter, _ *http.Request) {
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	writeJSON(w, http.StatusOK, s.remoteStatus())
}

func (s *Server) putRemote(w http.ResponseWriter, r *http.Request) {
	var in remoteRequest
	if err := decodeJSON(w, r, &in); err != nil || in.Port < 1024 || in.Port > 65535 {
		writeErr(w, http.StatusBadRequest, "端口须为 1024–65535")
		return
	}
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	old := s.settings.Get().Remote
	next := config.RemoteSettings{Enabled: in.Enabled, LAN: in.LAN, Port: in.Port, Secret: old.Secret}
	if in.Rotate || (next.Enabled && len(next.Secret) < 32) {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			writeErr(w, http.StatusInternalServerError, "无法生成远程密钥")
			return
		}
		next.Secret = hex.EncodeToString(secret[:])
	}
	keep := s.remoteSrv != nil && next.Enabled && remoteAddress(old) == remoteAddress(next)
	var ln net.Listener
	if next.Enabled && !keep {
		// Changing loopback/LAN mode on the same port requires releasing the old socket.
		if s.remoteSrv != nil && old.Port == next.Port {
			_ = s.remoteSrv.Close()
			s.remoteSrv = nil
		}
		var err error
		ln, err = net.Listen("tcp4", remoteAddress(next))
		if err != nil {
			s.restoreRemote(old)
			writeErr(w, http.StatusConflict, "无法监听远程端口："+err.Error())
			return
		}
	}
	if _, err := s.settings.Update(func(cur *config.Settings) { cur.Remote = next }); err != nil {
		if ln != nil {
			_ = ln.Close()
		}
		s.restoreRemote(old)
		writeErr(w, http.StatusInternalServerError, "无法保存远程设置")
		return
	}
	if !keep && s.remoteSrv != nil {
		_ = s.remoteSrv.Close()
		s.remoteSrv = nil
	}
	s.remoteErr = ""
	if ln != nil {
		s.serveRemote(ln)
	}
	if !keep || in.Rotate {
		s.phone.clear()
	}
	writeJSON(w, http.StatusOK, s.remoteStatus())
}

func (s *Server) restoreRemote(settings config.RemoteSettings) {
	if s.remoteSrv != nil || !settings.Enabled || len(settings.Secret) < 32 {
		return
	}
	ln, err := net.Listen("tcp4", remoteAddress(settings))
	if err != nil {
		s.remoteErr = "无法恢复远程端口：" + err.Error()
		return
	}
	s.serveRemote(ln)
}

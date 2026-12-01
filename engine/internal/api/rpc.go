package api

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"guiliu/engine/internal/download"
)

var rpcMethods = []string{
	"aria2.addUri", "aria2.addTorrent", "aria2.tellStatus", "aria2.tellActive", "aria2.tellWaiting", "aria2.tellStopped",
	"aria2.pause", "aria2.forcePause", "aria2.unpause", "aria2.pauseAll", "aria2.remove", "aria2.forceRemove",
	"aria2.removeDownloadResult", "aria2.getVersion", "aria2.getGlobalStat", "aria2.getGlobalOption", "system.listMethods", "system.multicall",
}

type rpcCall struct {
	Version string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcFault struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcFault       `json:"error,omitempty"`
}

func (s *Server) serveRPC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	const maxBody = 3 << 20
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcReply{Version: "2.0", Error: &rpcFault{-32700, "Cannot read request body"}})
		return
	}
	raw = bytes.TrimSpace(raw)
	if !json.Valid(raw) {
		writeJSON(w, http.StatusOK, rpcReply{Version: "2.0", Error: &rpcFault{-32700, "Parse error"}})
		return
	}
	if raw[0] == '[' {
		var batch []json.RawMessage
		_ = json.Unmarshal(raw, &batch)
		if len(batch) == 0 || len(batch) > 32 {
			writeJSON(w, http.StatusOK, rpcReply{Version: "2.0", Error: &rpcFault{-32600, "Expected 1 to 32 requests"}})
			return
		}
		var replies []rpcReply
		for _, req := range batch {
			if reply := s.replyRPC(req); reply != nil {
				replies = append(replies, *reply)
			}
		}
		if len(replies) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, replies)
		return
	}
	if reply := s.replyRPC(raw); reply != nil {
		writeJSON(w, http.StatusOK, reply)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) replyRPC(raw json.RawMessage) *rpcReply {
	var call rpcCall
	if err := json.Unmarshal(raw, &call); err != nil || call.Version != "2.0" || call.Method == "" {
		return &rpcReply{Version: "2.0", Error: &rpcFault{-32600, "Invalid request"}}
	}
	if len(call.ID) != 0 && call.ID[0] != '"' && call.ID[0] != 'n' && call.ID[0] != '-' && (call.ID[0] < '0' || call.ID[0] > '9') {
		return &rpcReply{Version: "2.0", Error: &rpcFault{-32600, "Invalid request id"}}
	}
	result, fault := s.dispatchRPC(call, true)
	if call.ID == nil {
		return nil
	}
	return &rpcReply{Version: "2.0", ID: call.ID, Result: result, Error: fault}
}

func (s *Server) dispatchRPC(call rpcCall, multi bool) (any, *rpcFault) {
	params := call.Params
	bad := &rpcFault{-32602, "Invalid parameters"}
	if call.Method == "system.multicall" && multi {
		var calls []struct {
			Method string            `json:"methodName"`
			Params []json.RawMessage `json:"params"`
		}
		if len(params) != 1 || json.Unmarshal(params[0], &calls) != nil || len(calls) > 32 {
			return nil, bad
		}
		results := make([]any, 0, len(calls))
		for _, item := range calls {
			result, fault := s.dispatchRPC(rpcCall{Method: item.Method, Params: item.Params}, false)
			if fault != nil {
				results = append(results, map[string]any{"faultCode": fault.Code, "faultString": fault.Message})
			} else {
				results = append(results, []any{result})
			}
		}
		return results, nil
	}
	remote := s.settings.Get().Remote
	var supplied string
	if !remote.Enabled || len(remote.Secret) < 32 || len(params) == 0 || json.Unmarshal(params[0], &supplied) != nil ||
		subtle.ConstantTimeCompare([]byte(supplied), []byte("token:"+remote.Secret)) != 1 {
		return nil, &rpcFault{1, "Unauthorized"}
	}
	params = params[1:]
	switch call.Method {
	case "system.listMethods":
		return rpcMethods, nil
	case "aria2.getVersion":
		return map[string]any{"version": s.version, "enabledFeatures": []string{"BitTorrent", "HTTPS"}}, nil
	case "aria2.getGlobalOption":
		settings := s.settings.Get()
		return map[string]string{"dir": settings.DownloadDir, "max-concurrent-downloads": strconv.Itoa(settings.MaxConcurrent)}, nil
	case "aria2.getGlobalStat":
		jobs := s.mgr.List()
		var speed int64
		var active, waiting, stopped int
		for _, job := range jobs {
			switch rpcStatus(job.Status) {
			case "active":
				active++
				speed += job.Speed
			case "waiting", "paused":
				waiting++
			default:
				stopped++
			}
		}
		return map[string]string{"downloadSpeed": strconv.FormatInt(speed, 10), "uploadSpeed": "0", "numActive": strconv.Itoa(active),
			"numWaiting": strconv.Itoa(waiting), "numStopped": strconv.Itoa(stopped), "numStoppedTotal": strconv.Itoa(stopped)}, nil
	case "aria2.addUri", "aria2.addTorrent":
		result, err := s.addRPCDownload(call.Method, params)
		return result, rpcOperationError(err)
	case "aria2.pauseAll":
		s.mgr.PauseAll()
		return "OK", nil
	case "aria2.tellActive", "aria2.tellWaiting", "aria2.tellStopped":
		return s.listRPCDownloads(call.Method, params)
	case "aria2.tellStatus", "aria2.pause", "aria2.forcePause", "aria2.unpause", "aria2.remove", "aria2.forceRemove", "aria2.removeDownloadResult":
		var gid string
		if len(params) == 0 || json.Unmarshal(params[0], &gid) != nil || gid == "" {
			return nil, bad
		}
		job, ok := s.mgr.Get(gid)
		if !ok {
			return nil, &rpcFault{1, "GID not found"}
		}
		if call.Method == "aria2.tellStatus" {
			var keys []string
			if len(params) > 1 && json.Unmarshal(params[1], &keys) != nil {
				return nil, bad
			}
			return rpcJob(job, keys), nil
		}
		return s.controlRPCDownload(call.Method, job)
	default:
		return nil, &rpcFault{-32601, "Method not found"}
	}
}

func rpcOperationError(err error) *rpcFault {
	if err == nil {
		return nil
	}
	return &rpcFault{1, err.Error()}
}

func (s *Server) addRPCDownload(method string, params []json.RawMessage) (any, error) {
	var uri string
	var seed []byte
	var options map[string]string
	if len(params) == 0 {
		return nil, errors.New("Expected URI or torrent data")
	}
	optIndex := 1
	if method == "aria2.addTorrent" {
		optIndex = 2
		var b64 string
		if json.Unmarshal(params[0], &b64) != nil {
			return nil, errors.New("Expected base64 torrent data")
		}
		var err error
		seed, err = base64.StdEncoding.DecodeString(b64)
		if err != nil || len(seed) == 0 || len(seed) > 2<<20 {
			return nil, errors.New("Invalid torrent data (up to 2 MiB)")
		}
		var webSeeds []string
		if len(params) > 1 && (json.Unmarshal(params[1], &webSeeds) != nil || len(webSeeds) > 0) {
			return nil, errors.New("Additional web seed URLs are unsupported")
		}
	} else {
		var links []string
		if json.Unmarshal(params[0], &links) != nil || len(links) != 1 {
			return nil, errors.New("Expected a single download URI")
		}
		uri = strings.TrimSpace(links[0])
	}
	if len(params) > optIndex && json.Unmarshal(params[optIndex], &options) != nil {
		return nil, errors.New("Expected options with string values")
	}
	if len(params) > optIndex+1 {
		return nil, errors.New("Explicit queue position is unsupported")
	}
	plan := download.Plan{Later: options["pause"] == "true"}
	if len(seed) > 0 || strings.HasPrefix(uri, "magnet:?") {
		job, err := s.mgr.CreatePlannedTorrent(uri, seed, "remote.torrent", "", nil, plan, download.TorrentOptions{Trackers: strings.Split(options["bt-tracker"], ",")})
		return job.ID, err
	}
	u, err := url.Parse(uri)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ftp" && u.Scheme != "ftps") || u.User != nil {
		return nil, errors.New("Expected an HTTP(S), FTP(S), or magnet URI without embedded credentials")
	}
	connections, _ := strconv.Atoi(options["split"])
	job, err := s.mgr.CreatePlanned(uri, "", options["out"], connections, "", plan)
	return job.ID, err
}

func (s *Server) controlRPCDownload(method string, job download.JobView) (any, *rpcFault) {
	var err error
	switch method {
	case "aria2.pause", "aria2.forcePause":
		err = s.mgr.Pause(job.ID)
	case "aria2.unpause":
		err = s.mgr.Resume(job.ID)
	case "aria2.remove", "aria2.forceRemove":
		err = s.mgr.Cancel(job.ID)
	case "aria2.removeDownloadResult":
		if job.Status == download.StatusCompleted || job.Status == download.StatusError || job.Status == download.StatusCanceled {
			err = s.mgr.Remove(job.ID)
		} else {
			err = errors.New("Task has not stopped")
		}
		if err == nil {
			return "OK", nil
		}
	}
	if err != nil {
		return nil, rpcOperationError(err)
	}
	return job.ID, nil
}

func (s *Server) listRPCDownloads(method string, params []json.RawMessage) (any, *rpcFault) {
	var offset, count int
	var keys []string
	keyIndex := 0
	if method != "aria2.tellActive" {
		if len(params) < 2 || json.Unmarshal(params[0], &offset) != nil || json.Unmarshal(params[1], &count) != nil || count < 0 {
			return nil, &rpcFault{-32602, "Expected offset and non-negative count"}
		}
		keyIndex = 2
	}
	if len(params) > keyIndex && json.Unmarshal(params[keyIndex], &keys) != nil {
		return nil, &rpcFault{-32602, "Expected list of keys"}
	}
	var matches []download.JobView
	for _, job := range s.mgr.List() {
		state := rpcStatus(job.Status)
		active, waiting := state == "active", state == "waiting" || state == "paused"
		if (method == "aria2.tellActive" && active) || (method == "aria2.tellWaiting" && waiting) || (method == "aria2.tellStopped" && !active && !waiting) {
			matches = append(matches, job)
		}
	}
	result := make([]map[string]any, 0)
	if method == "aria2.tellActive" {
		count = len(matches)
	}
	if offset < 0 {
		for i := len(matches) + offset; i >= 0 && len(result) < count; i-- {
			result = append(result, rpcJob(matches[i], keys))
		}
	} else {
		for i := offset; i < len(matches) && len(result) < count; i++ {
			result = append(result, rpcJob(matches[i], keys))
		}
	}
	return result, nil
}

func rpcStatus(status download.Status) string {
	switch status {
	case download.StatusDownloading:
		return "active"
	case download.StatusQueued:
		return "waiting"
	case download.StatusCompleted:
		return "complete"
	case download.StatusCanceled:
		return "removed"
	default:
		return string(status)
	}
}

func rpcJob(job download.JobView, keys []string) map[string]any {
	length, done := strconv.FormatInt(job.TotalSize, 10), strconv.FormatInt(job.Downloaded, 10)
	result := map[string]any{"gid": job.ID, "status": rpcStatus(job.Status), "dir": job.Dir,
		"totalLength": length, "completedLength": done, "downloadSpeed": strconv.FormatInt(job.Speed, 10),
		"uploadLength": "0", "uploadSpeed": "0", "connections": strconv.Itoa(job.Connections),
		"files": []any{map[string]any{"index": "1", "path": job.Path, "length": length, "completedLength": done,
			"selected": "true", "uris": []any{map[string]string{"uri": job.URL, "status": "used"}}}},
	}
	if job.Kind == download.KindTorrent {
		result["infoHash"] = job.InfoHash
		result["bittorrent"] = map[string]any{"info": map[string]string{"name": job.FileName}}
	}
	if job.Error != "" {
		result["errorCode"], result["errorMessage"] = "1", job.Error
	}
	if len(keys) == 0 {
		return result
	}
	selected := make(map[string]any, len(keys))
	for _, key := range keys {
		if value, ok := result[key]; ok {
			selected[key] = value
		}
	}
	return selected
}

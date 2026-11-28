package api

import (
	"encoding/base64"
	"net/http"

	"guiliu/engine/internal/download"
)

func (s *Server) previewTorrent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SeedFile string `json:"seedFile"`
	}
	if err := decodeJSONLimit(w, r, &in, 3<<20); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.SeedFile)
	if err != nil || len(raw) == 0 || len(raw) > 2<<20 {
		writeErr(w, http.StatusBadRequest, "无效的种子文件（最大 2 MiB）")
		return
	}
	files, err := download.TorrentSeedFiles(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, files)
}

func (s *Server) torrentFiles(w http.ResponseWriter, r *http.Request) {
	files, err := s.mgr.TorrentSelection(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, files)
}

func (s *Server) selectTorrentFiles(w http.ResponseWriter, r *http.Request) {
	var files []int
	if err := decodeJSONLimit(w, r, &files, 256<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.mgr.StartTorrentSelection(r.PathValue("id"), files)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) mediaTools(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, download.CurrentMediaTools())
}

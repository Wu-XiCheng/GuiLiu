package api

import "net/http"

func (s *Server) setTorrentSeeding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONLimit(w, r, &in, 1024); err != nil || in.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "请指定做种状态")
		return
	}
	job, err := s.mgr.SetTorrentSeeding(r.PathValue("id"), *in.Enabled)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

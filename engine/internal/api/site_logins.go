package api

import (
	"net/http"

	"guiliu/engine/internal/config"
)

func (s *Server) siteLogins(w http.ResponseWriter, r *http.Request) {
	store, err := s.mgr.SiteLogins()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "无法打开当前 Windows 用户的登录凭据")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var entry config.SiteLogin
		if err = decodeJSONLimit(w, r, &entry, 16<<10); err == nil {
			err = store.Save(entry)
		}
	case http.MethodDelete:
		err = store.Remove(r.URL.Query().Get("origin"))
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, store.List())
}

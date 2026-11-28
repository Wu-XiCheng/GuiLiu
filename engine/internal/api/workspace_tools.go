package api

import (
	"net/http"

	"guiliu/engine/internal/download"
)

func (s *Server) previewZIP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请输入 ZIP 下载链接")
		return
	}
	out, err := s.mgr.PreviewZIP(r.Context(), in.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createZIPJobs(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL       string `json:"url"`
		Dir       string `json:"dir"`
		Stamp     string `json:"stamp"`
		Selection []int  `json:"selection"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "ZIP 提取请求无效")
		return
	}
	out, err := s.mgr.CreateZIP(r.Context(), in.URL, in.Dir, in.Stamp, in.Selection)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) createCollection(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Base  string                    `json:"base"`
		Items []download.CollectionItem `json:"items"`
	}
	if err := decodeJSONLimit(w, r, &in, 1<<20); err != nil {
		writeErr(w, http.StatusBadRequest, "下载清单格式无效或文件过大")
		return
	}
	out, err := s.mgr.CreateCollection(in.Base, in.Items)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) indexJobFile(w http.ResponseWriter, r *http.Request) {
	out, err := s.mgr.IndexFile(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) locateJobFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Directory string `json:"directory"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请选择搜索目录")
		return
	}
	out, err := s.mgr.LocateFile(r.Context(), r.PathValue("id"), in.Directory)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) relinkJobFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请选择文件位置")
		return
	}
	out, err := s.mgr.RelinkFile(r.Context(), r.PathValue("id"), in.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

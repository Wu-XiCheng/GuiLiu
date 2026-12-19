package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"guiliu/engine/internal/config"
)

var trackerSources = map[string][]string{
	"ngosang": {
		"https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_best.txt",
		"https://ngosang.github.io/trackerslist/trackers_best.txt",
	},
	"xiu2": {
		"https://raw.githubusercontent.com/XIU2/TrackersListCollection/master/best.txt",
		"https://cf.trackerslist.com/best.txt",
	},
}

func (s *Server) loadTrackers(w http.ResponseWriter, r *http.Request) {
	urls := trackerSources[r.PathValue("source")]
	if len(urls) == 0 {
		writeErr(w, http.StatusNotFound, "未知 Tracker 来源")
		return
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = s.settings.HTTPProxy
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	for _, address := range urls {
		trackers, err := fetchTrackerList(r.Context(), client, address)
		if err == nil {
			writeJSON(w, http.StatusOK, trackers)
			return
		}
	}
	writeErr(w, http.StatusBadGateway, "无法从该来源导入 Tracker，请重试或切换来源")
}

func fetchTrackerList(ctx context.Context, client *http.Client, address string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Tracker 来源返回 HTTP %d", res.StatusCode)
	}
	const max = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || len(raw) > max {
		return nil, errors.New("无法读取 Tracker 列表")
	}
	var values []string
	for _, line := range strings.Split(strings.TrimPrefix(string(raw), "\ufeff"), "\n") {
		if items, err := config.Trackers([]string{line}); err == nil && len(items) > 0 {
			values = append(values, items[0])
		}
	}
	trackers, err := config.Trackers(values)
	if err != nil || len(trackers) == 0 {
		return nil, errors.New("来源中没有可导入的 HTTP(S) 或 UDP Tracker 列表")
	}
	return trackers, nil
}

func (s *Server) setTrackers(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if err := decodeJSONLimit(w, r, &raw, 512<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var in struct {
		Trackers     []string `json:"trackers"`
		PublicMagnet *bool    `json:"publicMagnet"`
	}
	var err error
	if raw[0] == '[' || string(raw) == "null" {
		err = json.Unmarshal(raw, &in.Trackers)
	} else {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "无效的 Tracker 设置")
		return
	}
	job, err := s.mgr.SetTorrentTrackers(r.PathValue("id"), in.Trackers, in.PublicMagnet)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) btNetwork(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.BTNetwork())
}

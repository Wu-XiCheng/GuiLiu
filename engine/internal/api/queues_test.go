package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
)

func TestDownloadQueueAPI(t *testing.T) {
	_, server, manager := newTestServer(t)
	request := func(method, path, body string, status int) *http.Response {
		t.Helper()
		res := do(t, authed(t, method, server.URL+path, body))
		if res.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, status)
		}
		return res
	}
	const queuePath = "/api/download-queues"
	const queueBody = `{"name":"文档","paused":true,"maxConcurrent":1}`
	request(http.MethodPost, queuePath, `{"name":"bad","window":{"start":"18:30"}}`, http.StatusBadRequest)
	res := request(http.MethodPost, queuePath, queueBody, http.StatusOK)
	var settings config.Settings
	if err := json.NewDecoder(res.Body).Decode(&settings); err != nil || len(settings.DownloadQueues) != 2 {
		t.Fatalf("create response: %+v, %v", settings.DownloadQueues, err)
	}
	queueID := settings.DownloadQueues[1].ID
	request(http.MethodPost, queuePath, queueBody, http.StatusConflict)
	request(http.MethodPut, "/api/settings", `{"maxConcurrent":4}`, http.StatusOK)
	request(http.MethodPost, "/api/jobs", `{"url":"https://example.com/f","later":true,"queueId":"missing"}`, http.StatusBadRequest)
	res = request(http.MethodPost, "/api/jobs", `{"url":"https://example.com/f","later":true,"queueId":"`+queueID+`"}`, http.StatusCreated)
	var job download.JobView
	if err := json.NewDecoder(res.Body).Decode(&job); err != nil || job.QueueID != queueID {
		t.Fatalf("create job response: %+v, %v", job, err)
	}
	request(http.MethodPut, queuePath+"/"+queueID, `{"name":"资料","maxConcurrent":2}`, http.StatusOK)
	request(http.MethodPut, queuePath+"/"+queueID+"/pause", `{"paused":true}`, http.StatusOK)
	request(http.MethodPut, "/api/jobs/"+job.ID+"/queue", `{"queueId":"default"}`, http.StatusOK)
	request(http.MethodPut, "/api/jobs/"+job.ID+"/queue", `{"queueId":"`+queueID+`"}`, http.StatusOK)
	request(http.MethodDelete, queuePath+"/default", "", http.StatusBadRequest)
	request(http.MethodDelete, queuePath+"/"+queueID, "", http.StatusOK)
	request(http.MethodPut, queuePath+"/"+queueID, queueBody, http.StatusNotFound)
	if saved, _ := manager.Get(job.ID); saved.QueueID != config.DefaultQueueID || saved.Status != download.StatusPaused {
		t.Fatalf("deleting queue must retain its job: %+v", saved)
	}
	request(http.MethodPost, "/api/jobs/"+job.ID+"/cancel", "", http.StatusOK)
	request(http.MethodPut, "/api/jobs/"+job.ID+"/queue", `{"queueId":"default"}`, http.StatusConflict)
}

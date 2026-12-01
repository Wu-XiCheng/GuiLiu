package api

import (
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"strings"

	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
)

var (
	errQueueLimit = errors.New("已达到队列数量上限")
	errQueueName  = errors.New("已有同名队列")
)

func (s *Server) saveDownloadQueue(w http.ResponseWriter, r *http.Request) {
	var queue config.DownloadQueue
	if err := decodeJSONLimit(w, r, &queue, 8<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	queue.ID = r.PathValue("id")
	creating := r.Method == http.MethodPost
	if creating {
		queue.ID = rand.Text()
	}
	if err := queue.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.updateDownloadQueues(w, func(settings *config.Settings) error {
		queues := settings.DownloadQueues
		for _, existing := range queues {
			if existing.ID != queue.ID && strings.EqualFold(existing.Name, queue.Name) {
				return errQueueName
			}
		}
		index := slices.IndexFunc(queues, func(item config.DownloadQueue) bool { return item.ID == queue.ID })
		if creating {
			if len(queues) >= config.MaxDownloadQueues {
				return errQueueLimit
			}
			settings.DownloadQueues = append(queues, queue)
		} else if index < 0 {
			return download.ErrQueueNotFound
		} else {
			queues[index] = queue
		}
		return nil
	})
}

func (s *Server) deleteDownloadQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == config.DefaultQueueID {
		writeErr(w, http.StatusBadRequest, "默认队列必须保留")
		return
	}
	s.updateDownloadQueues(w, func(settings *config.Settings) error {
		index := slices.IndexFunc(settings.DownloadQueues, func(item config.DownloadQueue) bool { return item.ID == id })
		if index < 0 {
			return download.ErrQueueNotFound
		}
		settings.DownloadQueues = slices.Delete(settings.DownloadQueues, index, index+1)
		return nil
	})
}

func (s *Server) setDownloadQueuePaused(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused *bool `json:"paused"`
	}
	if err := decodeJSONLimit(w, r, &in, 8<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Paused == nil {
		writeErr(w, http.StatusBadRequest, "请指定队列暂停状态")
		return
	}
	id := r.PathValue("id")
	s.updateDownloadQueues(w, func(settings *config.Settings) error {
		for i := range settings.DownloadQueues {
			if settings.DownloadQueues[i].ID == id {
				settings.DownloadQueues[i].Paused = *in.Paused
				return nil
			}
		}
		return download.ErrQueueNotFound
	})
}

func (s *Server) updateDownloadQueues(w http.ResponseWriter, edit func(*config.Settings) error) {
	out, err := s.settings.UpdateChecked(edit)
	switch {
	case errors.Is(err, download.ErrQueueNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errQueueLimit), errors.Is(err, errQueueName):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		s.mgr.ApplySettings()
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) moveJobToQueue(w http.ResponseWriter, r *http.Request) {
	var in struct {
		QueueID string `json:"queueId"`
	}
	if err := decodeJSONLimit(w, r, &in, 8<<10); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	job, err := s.mgr.MoveToQueue(r.PathValue("id"), in.QueueID)
	switch {
	case errors.Is(err, download.ErrQueueNotFound), errors.Is(err, download.ErrQueueJobNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, download.ErrQueueJobActive), errors.Is(err, download.ErrQueueJobCanceled):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, job)
	}
}

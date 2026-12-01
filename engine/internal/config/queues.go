package config

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const DefaultQueueID = "default"
const MaxDownloadQueues = 32

var queueIDPattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

// DownloadQueue controls dispatch within the global settings limits.
type DownloadQueue struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	MaxConcurrent int         `json:"maxConcurrent"` // zero uses the global cap
	Paused        bool        `json:"paused"`
	Window        QueueWindow `json:"window"`
}

func defaultDownloadQueue() DownloadQueue {
	return DownloadQueue{ID: DefaultQueueID, Name: "默认队列"}
}

func (q *DownloadQueue) Validate() error {
	q.Name = strings.TrimSpace(q.Name)
	switch {
	case !queueIDPattern.MatchString(q.ID):
		return errors.New("无效的队列标识")
	case q.Name == "" || utf8.RuneCountInString(q.Name) > 40 || strings.ContainsFunc(q.Name, unicode.IsControl):
		return errors.New("队列名称须为 1–40 个可显示字符")
	case q.MaxConcurrent < 0 || q.MaxConcurrent > 8:
		return errors.New("队列并发数须为 0–8")
	case !q.Window.Valid():
		return errors.New("队列时段需要两个不同的有效时间")
	default:
		return nil
	}
}

func (s Settings) HasQueue(id string) bool {
	for _, queue := range s.DownloadQueues {
		if queue.ID == id {
			return true
		}
	}
	return false
}

func (s *Store) ResolveQueueID(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur.HasQueue(id) {
		return id
	}
	return DefaultQueueID
}

func sanitizeQueues(queues []DownloadQueue) []DownloadQueue {
	out := []DownloadQueue{defaultDownloadQueue()}
	seen := make(map[string]bool)
	for _, queue := range queues {
		if queue.Validate() != nil || seen[queue.ID] {
			continue
		}
		if queue.ID == DefaultQueueID {
			out[0] = queue
		} else if len(out) < MaxDownloadQueues {
			out = append(out, queue)
		}
		seen[queue.ID] = true
	}
	return out
}

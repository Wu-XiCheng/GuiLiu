package download

import (
	"errors"
	"time"
)

// rangeIgnoredError means the server answered a ranged request with 200:
// it cannot resume ranges, so the job must restart as a single stream.
var rangeIgnoredError = errors.New("server ignored the Range header")

// Status is the lifecycle state of a download job.
type Status string

const (
	StatusQueued      Status = "queued"
	StatusDownloading Status = "downloading"
	StatusPaused      Status = "paused"
	StatusCompleted   Status = "completed"
	StatusError       Status = "error"
	StatusCanceled    Status = "canceled"
)

// Job kinds. A torrent task carries a magnet link or a stored .torrent instead
// of a plain URL, and its transfer is driven by the bittorrent client.
const (
	KindHTTP    = "http"
	KindTorrent = "torrent"
)

// Job priorities. A job with a higher rank is started before older ones so a
// user can push something urgent ahead of a long queue.
const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
)

// Segment is one contiguous byte range of the remote file.
// End is inclusive. Done counts bytes already written for this segment.
type Segment struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Done  int64 `json:"done"`
}

// Size is the full length of the segment.
func (s Segment) Size() int64 {
	if s.End < s.Start {
		return 0
	}
	return s.End - s.Start + 1
}

// JobView is what the HTTP API and the UI see. It is a plain snapshot and
// never carries runtime pointers, so it is safe to marshal concurrently.
type JobView struct {
	ID            string     `json:"id"`
	URL           string     `json:"url"`
	FinalURL      string     `json:"finalUrl"`
	FileName      string     `json:"fileName"`
	Path          string     `json:"path"`
	Dir           string     `json:"dir"`
	TotalSize     int64      `json:"totalSize"`
	Downloaded    int64      `json:"downloaded"`
	Speed         int64      `json:"speed"`
	Connections   int        `json:"connections"`
	Priority      string     `json:"priority"`
	QueueSeq      int64      `json:"queueSeq"`
	Kind          string     `json:"kind"`
	InfoHash      string     `json:"infoHash,omitempty"`
	Magnet        string     `json:"magnet,omitempty"`
	Peers         int        `json:"peers"`
	SupportsRange bool       `json:"supportsRange"`
	Status        Status     `json:"status"`
	Error         string     `json:"error,omitempty"`
	ContentType   string     `json:"contentType,omitempty"`
	Segments      []Segment  `json:"segments"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	CompletedAt   *time.Time `json:"completedAt,omitempty"`
}

// Progress returns a 0..1 ratio, or 0 when the total size is unknown.
func (v JobView) Progress() float64 {
	if v.TotalSize <= 0 {
		return 0
	}
	p := float64(v.Downloaded) / float64(v.TotalSize)
	if p > 1 {
		p = 1
	}
	if p < 0 {
		p = 0
	}
	return p
}

// persistedJob is the durable form written next to the target file.
type persistedJob struct {
	ID            string     `json:"id"`
	URL           string     `json:"url"`
	FinalURL      string     `json:"finalUrl"`
	FileName      string     `json:"fileName"`
	Path          string     `json:"path"`
	Dir           string     `json:"dir"`
	TotalSize     int64      `json:"totalSize"`
	SupportsRange bool       `json:"supportsRange"`
	ETag          string     `json:"etag,omitempty"`
	LastModified  string     `json:"lastModified,omitempty"`
	ContentType   string     `json:"contentType,omitempty"`
	Connections   int        `json:"connections"`
	Priority      string     `json:"priority,omitempty"`
	QueueSeq      int64      `json:"queueSeq,omitempty"`
	Kind          string     `json:"kind,omitempty"`
	InfoHash      string     `json:"infoHash,omitempty"`
	Magnet        string     `json:"magnet,omitempty"`
	SeedPath      string     `json:"seedPath,omitempty"`
	TorrentDone   int64      `json:"torrentDone,omitempty"`
	DirAuto       bool       `json:"dirAuto,omitempty"`
	DirSorted     bool       `json:"dirSorted,omitempty"`
	Status        Status     `json:"status"`
	Error         string     `json:"error,omitempty"`
	Segments      []Segment  `json:"segments"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	CompletedAt   *time.Time `json:"completedAt,omitempty"`
}

package download

import (
	"errors"
	"time"
)

// rangeIgnoredError means the server did not deliver the requested byte range:
// it cannot resume ranges, so the job must restart as a single stream.
var rangeIgnoredError = errors.New("server ignored the Range header")
var replacementChangedError = errors.New("新链接的文件或分片响应发生变化，已保留原进度")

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

// Plan controls when a new download may enter the scheduler.
type Plan struct {
	Later          bool           `json:"later,omitempty"`
	StartAt        *time.Time     `json:"startAt,omitempty"`
	Mirrors        []string       `json:"mirrors,omitempty"`
	SHA256         string         `json:"sha256,omitempty"`
	QueueID        string         `json:"queueId,omitempty"`
	BrowserHeaders BrowserHeaders `json:"browserHeaders,omitempty"`
}

type TorrentOptions struct {
	Trackers     []string `json:"trackers"`
	PublicMagnet bool     `json:"publicMagnet,omitempty"`
	SelectFiles  bool     `json:"selectFiles,omitempty"`
	Files        []int    `json:"files,omitempty"`
}

type TorrentFile struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
}

type TorrentDiagnostics struct {
	MetadataReady   bool `json:"metadataReady"`
	KnownPeers      int  `json:"knownPeers"`
	Seeders         int  `json:"seeders"`
	TrackerCount    int  `json:"trackerCount"`
	BootstrapActive bool `json:"bootstrapActive"`
	AwaitingFiles   bool `json:"awaitingFiles"`
	FileCount       int  `json:"fileCount"`
}

// Job kinds. A torrent task carries a magnet link or a stored .torrent instead
// of a plain URL, and its transfer is driven by the bittorrent client.
const (
	KindHTTP    = "http"
	KindFTP     = "ftp"
	KindSite    = "site"
	KindTorrent = "torrent"
	KindMedia   = "media"
	KindZIP     = "zip"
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
	ID             string              `json:"id"`
	URL            string              `json:"url"`
	Mirrors        []string            `json:"mirrors,omitempty"`
	ExpectedSHA256 string              `json:"expectedSha256,omitempty"`
	FinalURL       string              `json:"finalUrl"`
	SourceURL      string              `json:"sourceUrl,omitempty"`
	Checksum       string              `json:"checksum,omitempty"`
	Fingerprint    string              `json:"fingerprint,omitempty"`
	Diagnosis      string              `json:"diagnosis,omitempty"`
	Site           *SiteProgress       `json:"site,omitempty"`
	ArchiveEntry   string              `json:"archiveEntry,omitempty"`
	FileName       string              `json:"fileName"`
	Path           string              `json:"path"`
	Dir            string              `json:"dir"`
	TotalSize      int64               `json:"totalSize"`
	Downloaded     int64               `json:"downloaded"`
	Speed          int64               `json:"speed"`
	Connections    int                 `json:"connections"`
	Priority       string              `json:"priority"`
	QueueID        string              `json:"queueId"`
	QueueSeq       int64               `json:"queueSeq"`
	Kind           string              `json:"kind"`
	Category       string              `json:"category"`
	InfoHash       string              `json:"infoHash,omitempty"`
	Magnet         string              `json:"magnet,omitempty"`
	Trackers       []string            `json:"trackers,omitempty"`
	PublicMagnet   bool                `json:"publicMagnet,omitempty"`
	Seed           *SeedView           `json:"seed,omitempty"`
	BT             *TorrentDiagnostics `json:"bt,omitempty"`
	Peers          int                 `json:"peers"`
	SupportsRange  bool                `json:"supportsRange"`
	Status         Status              `json:"status"`
	Error          string              `json:"error,omitempty"`
	ContentType    string              `json:"contentType,omitempty"`
	Segments       []Segment           `json:"segments"`
	CreatedAt      time.Time           `json:"createdAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
	CompletedAt    *time.Time          `json:"completedAt,omitempty"`
	StartAt        *time.Time          `json:"startAt,omitempty"`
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
	ID                   string        `json:"id"`
	URL                  string        `json:"url"`
	Mirrors              []string      `json:"mirrors,omitempty"`
	FinalURL             string        `json:"finalUrl"`
	SourceURL            string        `json:"sourceUrl,omitempty"`
	BrowserSession       []byte        `json:"browserSession,omitempty"`
	StrictResume         bool          `json:"strictResume,omitempty"`
	Checksum             string        `json:"checksum,omitempty"`
	VerifySHA256         bool          `json:"verifySHA256,omitempty"`
	ChecksumName         string        `json:"checksumName,omitempty"`
	Fingerprint          string        `json:"fingerprint,omitempty"`
	ExpectedSHA256       string        `json:"expectedSha256,omitempty"`
	Issue                string        `json:"issue,omitempty"`
	Site                 *SiteOptions  `json:"siteOptions,omitempty"`
	SiteProgress         SiteProgress  `json:"siteProgress,omitzero"`
	ZIPSelection         *zipSelection `json:"zipSelection,omitempty"`
	FileName             string        `json:"fileName"`
	Path                 string        `json:"path"`
	Dir                  string        `json:"dir"`
	TotalSize            int64         `json:"totalSize"`
	SupportsRange        bool          `json:"supportsRange"`
	ETag                 string        `json:"etag,omitempty"`
	LastModified         string        `json:"lastModified,omitempty"`
	ContentType          string        `json:"contentType,omitempty"`
	Connections          int           `json:"connections"`
	Priority             string        `json:"priority,omitempty"`
	QueueID              string        `json:"queueId,omitempty"`
	QueueSeq             int64         `json:"queueSeq,omitempty"`
	Kind                 string        `json:"kind,omitempty"`
	InfoHash             string        `json:"infoHash,omitempty"`
	Magnet               string        `json:"magnet,omitempty"`
	SeedPath             string        `json:"seedPath,omitempty"`
	Trackers             []string      `json:"trackers,omitempty"`
	PublicMagnet         bool          `json:"publicMagnet,omitempty"`
	TorrentSelection     []int         `json:"torrentSelection,omitempty"`
	TorrentFileList      []TorrentFile `json:"torrentFileList,omitempty"`
	SelectTorrentFiles   bool          `json:"selectTorrentFiles,omitempty"`
	AwaitingTorrentFiles bool          `json:"awaitingTorrentFiles,omitempty"`
	Seed                 SeedView      `json:"seed,omitzero"`
	TorrentDone          int64         `json:"torrentDone,omitempty"`
	DirAuto              bool          `json:"dirAuto,omitempty"`
	DirSorted            bool          `json:"dirSorted,omitempty"`
	Status               Status        `json:"status"`
	Error                string        `json:"error,omitempty"`
	Segments             []Segment     `json:"segments"`
	CreatedAt            time.Time     `json:"createdAt"`
	UpdatedAt            time.Time     `json:"updatedAt"`
	CompletedAt          *time.Time    `json:"completedAt,omitempty"`
	StartAt              *time.Time    `json:"startAt,omitempty"`
	Waiting              bool          `json:"waiting,omitempty"`
}

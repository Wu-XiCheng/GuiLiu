package download

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

type httpStatusError struct {
	operation string
	status    int
}

func (e httpStatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", e.operation, e.status)
}

func diagnoseError(err error) string {
	var status httpStatusError
	if errors.As(err, &status) {
		switch status.status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusGone:
			return "link_rejected"
		case http.StatusTooManyRequests:
			return "server_throttle"
		case http.StatusNotFound:
			return "link_missing"
		}
		if status.status >= 500 {
			return "server_error"
		}
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "network_timeout"
	}
	var disk *os.PathError
	if errors.As(err, &disk) {
		return "file_io"
	}
	return ""
}

// diagnosisLocked describes observations from the transfer. Caller holds j.mu.
func (j *Job) diagnosisLocked(speed int64) string {
	switch j.status {
	case StatusQueued:
		if j.startAt != nil && j.startAt.After(time.Now()) {
			return "scheduled"
		}
		if j.waiting {
			return "queue_wait"
		}
		return "probing"
	case StatusError:
		return j.issue
	case StatusDownloading:
	default:
		return ""
	}
	if j.checksum == "checking" {
		return "checking"
	}
	if j.fingerprinting {
		return "fingerprinting"
	}
	now := time.Now()
	if j.diskWriters.Load() > 0 {
		if since := j.diskSince.Load(); since > 0 && now.Sub(time.Unix(0, since)) >= 750*time.Millisecond {
			return "disk_wait"
		}
	}
	if j.kind == KindTorrent && !j.bt.MetadataReady {
		return "bt_metadata"
	}
	if speed > 0 {
		return ""
	}
	if now.Sub(j.transferStarted) < 6*time.Second {
		return ""
	}
	if j.kind == KindTorrent && j.peers == 0 {
		return "bt_no_peers"
	}
	if j.kind == KindTorrent && j.bt.Seeders == 0 {
		return "bt_no_seeders"
	}
	if j.issue != "" && now.Sub(j.issueAt) < 20*time.Second {
		return j.issue
	}
	return "waiting_data"
}

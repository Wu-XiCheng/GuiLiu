package download

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// statePath is where this job's resume sidecar lives. State is kept in the app
// data directory (not next to the download) so moving a finished file never
// leaves litter behind.
func (j *Job) statePath() string {
	return filepath.Join(j.mgr.stateDir, j.ID+".json")
}

// persistedLocked snapshots the durable fields. Caller holds j.mu.
func (j *Job) persistedLocked() persistedJob {
	segs := make([]Segment, len(j.segments))
	copy(segs, j.segments)
	for i := range segs {
		if i < len(j.segDone) {
			segs[i].Done = j.segDone[i].Load()
		}
	}
	return persistedJob{
		ID:                   j.ID,
		URL:                  j.URL,
		FinalURL:             j.finalURL,
		SourceURL:            j.sourceURL,
		StrictResume:         j.strictResume,
		Checksum:             j.checksum,
		VerifySHA256:         j.verifySHA256,
		ChecksumName:         j.checksumName,
		Fingerprint:          j.fingerprint,
		ExpectedSHA256:       j.expectedSHA256,
		Issue:                j.issue,
		ZIPSelection:         j.zipSelection,
		FileName:             j.fileName,
		Path:                 j.path,
		Dir:                  j.dir,
		TotalSize:            j.totalSize,
		Priority:             j.priority,
		QueueSeq:             j.queueSeq.Load(),
		Kind:                 j.kind,
		InfoHash:             j.infoHash,
		Magnet:               j.magnet,
		SeedPath:             j.seedPath,
		Trackers:             append([]string(nil), j.trackers...),
		PublicMagnet:         j.publicMagnet,
		TorrentSelection:     append([]int(nil), j.torrentSelection...),
		TorrentFileList:      append([]TorrentFile(nil), j.torrentFileList...),
		SelectTorrentFiles:   j.selectTorrentFiles,
		AwaitingTorrentFiles: j.bt.AwaitingFiles,
		TorrentDone:          j.torrentDone,
		DirAuto:              j.dirAuto,
		DirSorted:            j.dirSorted,
		SupportsRange:        j.supportsRange,
		ETag:                 j.etag,
		LastModified:         j.lastModified,
		ContentType:          j.contentType,
		Connections:          j.connections,
		Status:               j.status,
		Error:                j.errMsg,
		Segments:             segs,
		CreatedAt:            j.createdAt,
		UpdatedAt:            j.updatedAt,
		CompletedAt:          j.completedAt,
		StartAt:              j.startAt,
		Waiting:              j.waiting,
	}
}

// saveState writes the resume sidecar atomically. Failures are logged, never
// fatal: losing one second of progress must not kill a download.
func (j *Job) saveState() {
	j.saveMu.Lock()
	defer j.saveMu.Unlock()

	j.mu.RLock()
	p := j.persistedLocked()
	j.mu.RUnlock()

	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	path := j.statePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

func loadPersisted(path string) (*persistedJob, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p persistedJob
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || p.URL == "" {
		return nil, errors.New("state file is missing id/url")
	}
	return &p, nil
}

// removeState deletes this job's sidecar. Missing files are fine.
func (j *Job) removeState() {
	if err := os.Remove(j.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "guiliu: remove state %s: %v\n", j.statePath(), err)
	}
}

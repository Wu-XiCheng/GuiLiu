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
		Mirrors:              append([]string(nil), j.mirrors...),
		SourceURL:            j.sourceURL,
		BrowserSession:       j.browserSession,
		StrictResume:         j.strictResume,
		Checksum:             j.checksum,
		VerifySHA256:         j.verifySHA256,
		ChecksumName:         j.checksumName,
		Fingerprint:          j.fingerprint,
		ExpectedSHA256:       j.expectedSHA256,
		Issue:                j.issue,
		ZIPSelection:         j.zipSelection,
		Site:                 j.site,
		SiteProgress:         j.siteProgress,
		FileName:             j.fileName,
		Path:                 j.path,
		Dir:                  j.dir,
		TotalSize:            j.totalSize,
		Priority:             j.priority,
		QueueID:              j.queueID,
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
		Seed:                 SeedView{Enabled: j.seed.Enabled, Uploaded: j.seed.Uploaded, Error: j.seed.Error},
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

// saveState writes the resume sidecar atomically. Periodic snapshots are best
// effort so a failed write does not interrupt a live transfer.
func (j *Job) saveState() {
	j.saveMu.Lock()
	defer j.saveMu.Unlock()

	j.mu.RLock()
	if j.status == StatusCanceled {
		j.mu.RUnlock()
		return
	}
	p := j.persistedLocked()
	j.mu.RUnlock()

	_ = j.writeState(p)
}

// writeState writes a snapshot while the caller holds saveMu.
func (j *Job) writeState(p persistedJob) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := j.statePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
	j.saveMu.Lock()
	defer j.saveMu.Unlock()
	if err := os.Remove(j.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "guiliu: remove state %s: %v\n", j.statePath(), err)
	}
}

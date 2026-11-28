package download

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestMagnetWaitsForFileSelectionAndDownloadsOnlySelectedFile(t *testing.T) {
	m, dest := newTestManager(t)
	source := t.TempDir()
	const folder = "selection-fixture"
	if err := os.Mkdir(filepath.Join(source, folder), 0o700); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"keep.bin", "skip.bin"} {
		payload := bytes.Repeat([]byte{byte(i + 1)}, 32768)
		if err := os.WriteFile(filepath.Join(source, folder, name), payload, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := &metainfo.Info{PieceLength: 16384}
	if err := info.BuildFromFilePath(filepath.Join(source, folder)); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	meta := metainfo.MetaInfo{InfoBytes: infoBytes}
	var seedData bytes.Buffer
	if err := meta.Write(&seedData); err != nil {
		t.Fatal(err)
	}
	list, err := TorrentSeedFiles(seedData.Bytes())
	if err != nil || len(list) != 2 {
		t.Fatalf("preview = %v: %v", list, err)
	}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.Seed, cfg.ListenPort = source, true, 0
	cfg.NoDefaultPortForwarding, cfg.NoDHT, cfg.DisableIPv6 = true, true, true
	seeder, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer seeder.Close()
	seed, err := seeder.AddTorrent(&meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.VerifyData(); err != nil {
		t.Fatal(err)
	}
	peer := fmt.Sprintf("127.0.0.1:%d", seeder.LocalPort())
	magnet := "magnet:?xt=urn:btih:" + meta.HashInfoBytes().HexString()
	view, err := m.CreatePlannedTorrent(magnet, nil, "", "", []string{peer}, Plan{}, TorrentOptions{SelectFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	paused := waitStatus(t, m, view.ID, StatusPaused, 15*time.Second)
	if paused.BT == nil || !paused.BT.AwaitingFiles || paused.Downloaded != 0 {
		t.Fatalf("expected metadata-only wait: %+v", paused)
	}
	files, err := m.TorrentSelection(view.ID)
	if err != nil || len(files) != len(list) || files[0] != list[0] || files[1] != list[1] {
		t.Fatalf("magnet preview = %v: %v", files, err)
	}
	if err := m.Resume(view.ID); err == nil {
		t.Fatal("resume skipped file selection")
	}
	if _, err := m.StartTorrentSelection(view.ID, []int{files[0].Index}); err != nil {
		t.Fatal(err)
	}
	finished := waitStatus(t, m, view.ID, StatusCompleted, 15*time.Second)
	if finished.TotalSize != files[0].Size || finished.Downloaded != files[0].Size {
		t.Fatalf("wrong selection total: %+v", finished)
	}
	payload, err := os.ReadFile(finished.Path)
	if err != nil || !bytes.Equal(payload, bytes.Repeat([]byte{1}, 32768)) {
		t.Fatalf("selected file failed validation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, folder, "skip.bin")); !os.IsNotExist(err) {
		t.Fatalf("unselected file was downloaded: %v", err)
	}
}

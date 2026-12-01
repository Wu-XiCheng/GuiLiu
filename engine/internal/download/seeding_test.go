package download

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"guiliu/engine/internal/config"
)

func TestCompletedTorrentSeedsAfterRestart(t *testing.T) {
	m, dir := newTestManager(t)
	source := t.TempDir()
	payload := makePayload(256 << 10)
	const name = "seeding-fixture.bin"
	if err := os.WriteFile(filepath.Join(source, name), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	private := true
	info := metainfo.Info{PieceLength: 16384, Private: &private}
	if err := info.BuildFromFilePath(filepath.Join(source, name)); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	meta := metainfo.MetaInfo{InfoBytes: infoBytes}
	var raw bytes.Buffer
	if err := meta.Write(&raw); err != nil {
		t.Fatal(err)
	}
	createClient := func(dir string, allowSeed bool) (*torrent.Client, *torrent.Torrent) {
		t.Helper()
		cfg := torrent.NewDefaultClientConfig()
		cfg.DataDir, cfg.Seed, cfg.ListenPort = dir, allowSeed, 0
		cfg.NoDefaultPortForwarding, cfg.NoDHT, cfg.DisableIPv6 = true, true, true
		client, err := torrent.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := client.AddTorrent(&meta)
		if err != nil {
			client.Close()
			t.Fatal(err)
		}
		return client, handle
	}
	original, handle := createClient(source, true)
	defer func() {
		if original != nil {
			original.Close()
		}
	}()
	if err := handle.VerifyData(); err != nil {
		t.Fatal(err)
	}
	job, err := m.CreateTorrent("", raw.Bytes(), "fixture.torrent", "", []string{fmt.Sprintf("127.0.0.1:%d", original.LocalPort())})
	if err != nil {
		t.Fatal(err)
	}
	completed := waitStatus(t, m, job.ID, StatusCompleted, 12*time.Second)
	if completed.Seed == nil || completed.Seed.Enabled || completed.Seed.Active {
		t.Fatalf("seeding should require opt-in: %+v", completed)
	}
	original.Close()
	original = nil
	if _, err := m.SetTorrentSeeding(job.ID, true); err != nil {
		t.Fatal(err)
	}
	awaitSeed := func(m *Manager, wantUpload bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			current, ok := m.Get(job.ID)
			if !ok {
				t.Fatal("completed torrent disappeared")
			}
			if current.Seed != nil && current.Seed.Active && (!wantUpload || current.Seed.Uploaded > 0) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("did not seed: %+v", current.Seed)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	awaitSeed(m, false)
	root := filepath.Dir(m.stateDir)
	m.Close()
	store, err := config.Load(m.settings.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err = NewManager(store, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	awaitSeed(m, false)
	receiverDir := t.TempDir()
	receiver, transfer := createClient(receiverDir, false)
	defer receiver.Close()
	transfer.AddPeers([]torrent.PeerInfo{{Addr: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(m.BTNetwork().Port))}})
	transfer.DownloadAll()
	awaitSeed(m, true)
	deadline := time.Now().Add(10 * time.Second)
	for !transfer.Complete().Bool() {
		if time.Now().After(deadline) {
			t.Fatal("peer did not complete from GuiLiu")
		}
		time.Sleep(25 * time.Millisecond)
	}
	data, err := os.ReadFile(filepath.Join(receiverDir, name))
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("received wrong bytes: %v", err)
	}
	stopped, err := m.SetTorrentSeeding(job.ID, false)
	if err != nil || stopped.Seed.Enabled || stopped.Downloaded != int64(len(payload)) {
		t.Fatalf("stop changed completed download: %+v, %v", stopped, err)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

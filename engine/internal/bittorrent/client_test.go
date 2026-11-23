package bittorrent

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// TestDownloadFromLocalSeed builds a torrent, seeds it from one client and
// pulls it back through our wrapper. It is the end-to-end proof that the
// embedded client, the metadata path and the on-disk layout all work without
// touching the public swarm.
func TestDownloadFromLocalSeed(t *testing.T) {
	root := t.TempDir()

	// Payload: deterministic 4 MiB so a mismatch is reproducible.
	payload := make([]byte, 4<<20)
	for i := range payload {
		payload[i] = byte(i*7 + 3)
	}
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(srcDir, "payload.bin")
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	info := &metainfo.Info{PieceLength: 256 << 10}
	if err := info.BuildFromFilePath(srcPath); err != nil {
		t.Fatalf("build info: %v", err)
	}
	rawInfo, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("marshal info: %v", err)
	}
	mi := metainfo.MetaInfo{InfoBytes: rawInfo}
	var torrentBytes bytes.Buffer
	if err := mi.Write(&torrentBytes); err != nil {
		t.Fatalf("write torrent: %v", err)
	}

	// Seeder.
	seedCfg := torrent.NewDefaultClientConfig()
	seedCfg.DataDir = srcDir
	seedCfg.Seed = true
	seedCfg.ListenPort = 0
	seedCfg.NoDefaultPortForwarding = true
	seedCfg.DisableIPv6 = true
	seeder, err := torrent.NewClient(seedCfg)
	if err != nil {
		t.Fatalf("start seeder: %v", err)
	}
	defer seeder.Close()

	seedTorrent, err := seeder.AddTorrent(&mi)
	if err != nil {
		t.Fatalf("seed torrent: %v", err)
	}
	if err := seedTorrent.VerifyData(); err != nil {
		t.Fatalf("verify seed data: %v", err)
	}
	seedPort := seeder.LocalPort()
	if seedPort == 0 {
		t.Fatal("seeder did not listen on a TCP port")
	}

	// Leecher, through the wrapper under test.
	dstDir := filepath.Join(root, "dst")
	client := New(func() string { return dstDir }, filepath.Join(root, "meta"))
	defer client.Close()

	leech, err := client.AddSeedBytes("payload.torrent", torrentBytes.Bytes())
	if err != nil {
		t.Fatalf("add seed bytes: %v", err)
	}
	select {
	case <-leech.GotInfo():
	case <-time.After(10 * time.Second):
		t.Fatal("metadata did not arrive")
	}
	leech.AddPeers([]torrent.PeerInfo{
		{Addr: netip.MustParseAddrPort(fmt.Sprintf("127.0.0.1:%d", seedPort))},
	})
	leech.DownloadAll()

	deadline := time.Now().Add(45 * time.Second)
	for leech.BytesMissing() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("download stalled at %d/%d bytes", leech.BytesCompleted(), leech.Length())
		}
		time.Sleep(100 * time.Millisecond)
	}

	got, err := os.ReadFile(filepath.Join(dstDir, "payload.bin"))
	if err != nil {
		t.Fatalf("read downloaded payload: %v", err)
	}
	if want, have := sha256.Sum256(payload), sha256.Sum256(got); want != have {
		t.Fatalf("payload mismatch: want %x got %x", want, have)
	}
}

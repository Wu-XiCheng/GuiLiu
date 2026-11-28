package download

import (
	"bytes"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestPublicMagnetFindsMetadataThroughSupplementalTracker(t *testing.T) {
	m, _ := newTestManager(t)
	src := t.TempDir()
	const name = "tracker-fixture.bin"
	payload := bytes.Repeat([]byte("local verified metadata and payload\n"), 1024)
	if err := os.WriteFile(filepath.Join(src, name), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	info := &metainfo.Info{PieceLength: 16384}
	if err := info.BuildFromFilePath(filepath.Join(src, name)); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	meta := metainfo.MetaInfo{InfoBytes: infoBytes}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.Seed, cfg.ListenPort = src, true, 0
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
	announced := make(chan struct{}, 1)
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("info_hash") {
			select {
			case announced <- struct{}{}:
			default:
			}
		}
		var peers [6]byte
		copy(peers[:4], net.IPv4(127, 0, 0, 1).To4())
		binary.BigEndian.PutUint16(peers[4:], uint16(seeder.LocalPort()))
		_ = bencode.NewEncoder(w).Encode(map[string]any{"interval": 300, "peers": string(peers[:])})
	}))
	defer tracker.Close()
	addresses := []string{tracker.URL + "/announce"}
	job, err := m.CreatePlannedTorrent("magnet:?xt=urn:btih:"+meta.HashInfoBytes().HexString(), nil, "", "", nil, Plan{}, TorrentOptions{Trackers: addresses})
	if err != nil {
		t.Fatal(err)
	}
	waiting := waitStatus(t, m, job.ID, StatusDownloading, 5*time.Second)
	if waiting.BT == nil || waiting.BT.MetadataReady || waiting.BT.BootstrapActive {
		t.Fatal("unconfirmed magnet should wait for metadata without supplemental announces")
	}
	public := true
	if _, err := m.SetTorrentTrackers(job.ID, addresses, &public); err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, m, job.ID, StatusCompleted, 20*time.Second)
	select {
	case <-announced:
	default:
		t.Fatal("tracker was not used to find the seeder")
	}
	got, err := os.ReadFile(done.Path)
	if err != nil || !bytes.Equal(got, payload) || done.BT == nil || !done.BT.MetadataReady {
		t.Fatalf("download not verified: %v", err)
	}
}

func TestPrivateMetadataRestoresOriginalTrackers(t *testing.T) {
	m, _ := newTestManager(t)
	private := true
	info, err := bencode.Marshal(&metainfo.Info{Name: "private.bin", Length: 1, PieceLength: 16384, Pieces: make([]byte, 20), Private: &private})
	if err != nil {
		t.Fatal(err)
	}
	meta := metainfo.MetaInfo{InfoBytes: info}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("d8:intervali300e5:peers0:e")) }))
	defer server.Close()
	base, extra := server.URL+"/private", server.URL+"/public"
	magnet := meta.Magnet(nil, nil)
	magnet.Trackers = []string{base}
	view, err := m.CreatePlannedTorrent(magnet.String(), nil, "", "", nil, Plan{Later: true}, TorrentOptions{Trackers: []string{extra}, PublicMagnet: true})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := m.job(view.ID)
	tor, err := job.openTorrent()
	if err != nil {
		t.Fatal(err)
	}
	job.mu.Lock()
	job.applyTrackersLocked(false)
	bootstrapping := job.bt.BootstrapActive
	job.mu.Unlock()
	if !bootstrapping {
		t.Fatal("public lookup was not activated")
	}
	if err := tor.SetInfoBytes(info); err != nil {
		t.Fatal(err)
	}
	replacement, err := job.restorePrivateSwarm(tor)
	if err != nil || replacement == tor {
		t.Fatalf("private swarm was not re-created: %v", err)
	}
	restored := replacement.Metainfo()
	if got := restored.UpvertedAnnounceList(); !reflect.DeepEqual([][]string(got), [][]string{{base}}) {
		t.Fatalf("unexpected private tracker list: %v", got)
	}
}

package download

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"guiliu/engine/internal/config"
)

func TestSupplementalTrackersRespectPrivateSeeds(t *testing.T) {
	for _, private := range []bool{false, true} {
		m, _ := newTestManager(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("d8:intervali300e5:peers0:e"))
		}))
		t.Cleanup(server.Close)
		original, supplemental, global := server.URL+"/original", server.URL+"/extra", server.URL+"/global"
		if _, err := m.settings.Update(func(s *config.Settings) { s.TorrentTrackers = []string{global} }); err != nil {
			t.Fatal(err)
		}
		infoBytes, err := bencode.Marshal(&metainfo.Info{Name: "sample.bin", Length: 1, PieceLength: 16384, Pieces: make([]byte, 20), Private: &private})
		if err != nil {
			t.Fatal(err)
		}
		meta := metainfo.MetaInfo{InfoBytes: infoBytes, Announce: original}
		var seed bytes.Buffer
		if err := meta.Write(&seed); err != nil {
			t.Fatal(err)
		}
		created, err := m.CreatePlannedTorrent("", seed.Bytes(), "sample.torrent", "", nil, Plan{Later: true}, TorrentOptions{})
		if err != nil {
			t.Fatal(err)
		}
		job, _ := m.job(created.ID)
		tor, err := job.openTorrent()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.SetTorrentTrackers(created.ID, []string{supplemental, supplemental}, nil); err != nil {
			t.Fatal(err)
		}
		want := [][]string{{original}}
		if !private {
			want = append(want, []string{supplemental}, []string{global})
		}
		snapshot := tor.Metainfo()
		if got := snapshot.UpvertedAnnounceList(); !reflect.DeepEqual([][]string(got), want) {
			t.Fatalf("private=%t: trackers %v, want %v", private, got, want)
		}
		p, err := loadPersisted(job.statePath())
		if err != nil || !reflect.DeepEqual(p.Trackers, []string{supplemental}) {
			t.Fatalf("per-task tracker was not persisted: %v", err)
		}
		if !private {
			if _, err := m.SetTorrentTrackers(created.ID, nil, nil); err != nil {
				t.Fatal(err)
			}
			snapshot := tor.Metainfo()
			if got := snapshot.UpvertedAnnounceList(); !reflect.DeepEqual([][]string(got), [][]string{{original}, {global}}) {
				t.Fatalf("removing a supplemental tracker changed other tiers: %v", got)
			}
		}
	}
}

package download

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestMediaManifestDownloadAndMerge(t *testing.T) {
	tools := CurrentMediaTools()
	probe, err := exec.LookPath("ffprobe")
	if tools.YTDLP == "" || tools.FFmpeg == "" || err != nil {
		t.Skip("requires yt-dlp, FFmpeg and ffprobe")
	}
	for _, test := range []struct {
		name, manifest string
		args           []string
	}{
		{"HLS", "demo.m3u8", []string{"-f", "hls", "-hls_playlist_type", "vod", "-hls_time", "1"}},
		{"DASH", "demo.mpd", []string{"-f", "dash", "-adaptation_sets", "id=0,streams=v id=1,streams=a", "-seg_duration", "1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			args := []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=blue:s=96x64:r=10", "-f", "lavfi", "-i", "sine=frequency=800:sample_rate=44100", "-t", "2",
				"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "10", "-c:a", "aac"}
			cmd := exec.Command(tools.FFmpeg, append(append(args, test.args...), test.manifest)...)
			cmd.Dir = root
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("fixture build: %v: %s", err, output)
			}
			server := httptest.NewServer(http.FileServer(http.Dir(root)))
			defer server.Close()
			m, _ := newTestManager(t)
			job, err := m.CreateMedia(server.URL+"/"+test.manifest, "", "fixture", "", Plan{})
			if err != nil {
				t.Fatal(err)
			}
			done := waitStatus(t, m, job.ID, StatusCompleted, 25*time.Second)
			if done.Path == "" || done.Downloaded == 0 || filepath.Ext(done.Path) == filepath.Ext(test.manifest) {
				t.Fatalf("expected a finished media file: %+v", done)
			}
			out, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "json", done.Path).Output()
			if err != nil {
				t.Fatal(err)
			}
			var metadata struct {
				Streams []struct {
					Codec string `json:"codec_type"`
				} `json:"streams"`
			}
			if err := json.Unmarshal(out, &metadata); err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, stream := range metadata.Streams {
				seen[stream.Codec] = true
			}
			if !seen["audio"] || !seen["video"] {
				t.Fatalf("final file is missing a track: %s", out)
			}
		})
	}
}

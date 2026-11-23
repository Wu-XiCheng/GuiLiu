// Command seedtool serves a generated payload over BitTorrent.
//
// It exists so the download path can be exercised end to end on one machine:
// the tool writes a deterministic payload, seeds it, and prints a magnet link
// plus a peer address that the app can dial directly (no tracker, no DHT).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"
)

func main() {
	dir := flag.String("dir", "", "directory holding the payload (empty creates a temp one)")
	name := flag.String("name", "seed-payload.bin", "payload file name")
	size := flag.Int64("size", 32<<20, "payload size in bytes")
	port := flag.Int("port", 0, "listen port; 0 lets the OS pick one")
	rateMB := flag.Int("rate", 0, "upload ceiling in MiB/s (0 leaves it unbounded)")
	torrentOut := flag.String("save-torrent", "", "write the .torrent metainfo to this path")
	flag.Parse()

	if *dir == "" {
		d, err := os.MkdirTemp("", "guiliu-seed-")
		if err != nil {
			log.Fatalf("create temp dir: %v", err)
		}
		*dir = d
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatalf("create dir: %v", err)
	}
	path := filepath.Join(*dir, *name)
	sum, err := ensurePayload(path, *size)
	if err != nil {
		log.Fatalf("write payload: %v", err)
	}

	info := metainfo.Info{PieceLength: 512 << 10}
	if err := info.BuildFromFilePath(path); err != nil {
		log.Fatalf("build metainfo: %v", err)
	}
	var infoBytes []byte
	infoBytes, err = bencode.Marshal(info)
	if err != nil {
		log.Fatalf("encode info: %v", err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	// Handing the same metainfo to the app as a .torrent lets the file path be
	// tested without going through a magnet round trip.
	if *torrentOut != "" {
		raw, err := bencode.Marshal(mi)
		if err != nil {
			log.Fatalf("encode torrent: %v", err)
		}
		if err := os.WriteFile(*torrentOut, raw, 0o644); err != nil {
			log.Fatalf("write torrent: %v", err)
		}
	}

	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = *dir
	cfg.Seed = true
	cfg.NoDefaultPortForwarding = true
	cfg.DisableIPv6 = true
	cfg.NoDHT = true
	cfg.DisableTrackers = true
	cfg.ListenPort = *port
	if *rateMB > 0 {
		cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(*rateMB<<20), 1<<20)
	}
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		log.Fatalf("start seeder: %v", err)
	}
	defer cl.Close()

	t, err := cl.AddTorrent(&mi)
	if err != nil {
		log.Fatalf("add torrent: %v", err)
	}
	<-t.GotInfo()
	t.VerifyData()

	fmt.Printf("SEED peer=127.0.0.1:%d\n", cl.LocalPort())
	fmt.Printf("SEED infoHash=%s\n", mi.HashInfoBytes().HexString())
	fmt.Printf("SEED size=%d\n", info.TotalLength())
	fmt.Printf("SEED sha256=%s\n", sum)
	fmt.Printf("SEED file=%s\n", path)
	hash := mi.HashInfoBytes()
	fmt.Printf("SEED magnet=%s\n", mi.Magnet(&hash, &info).String())
	fmt.Println("SEED ready")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	fmt.Println("SEED stopping")
}

// ensurePayload writes size bytes of reproducible pseudo-random data when the
// file is missing or the wrong length, and returns the sha256 of what is on
// disk so the downloader can be checked byte for byte.
func ensurePayload(path string, size int64) (string, error) {
	if st, err := os.Stat(path); err == nil && st.Size() == size {
		return fileSHA256(path)
	}
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	// A simple xorshift keeps the content reproducible without allocating the
	// whole payload in memory.
	buf := make([]byte, 1<<20)
	var state uint64 = 0x9e3779b97f4a7c15
	for written := int64(0); written < size; {
		for i := 0; i < len(buf); i += 8 {
			state ^= state << 13
			state ^= state >> 7
			state ^= state << 17
			for k := 0; k < 8; k++ {
				buf[i+k] = byte(state >> (8 * k))
			}
		}
		n := int64(len(buf))
		if rest := size - written; rest < n {
			n = rest
		}
		if _, err := f.Write(buf[:n]); err != nil {
			return "", err
		}
		written += n
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return fileSHA256(path)
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

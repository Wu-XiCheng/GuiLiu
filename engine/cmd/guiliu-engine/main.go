package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"guiliu/engine/internal/api"
	"guiliu/engine/internal/config"
	"guiliu/engine/internal/download"
	"guiliu/engine/internal/procwatch"
	"guiliu/engine/internal/version"
)

func main() {
	dataDir := flag.String("data-dir", "", "data directory for settings and job state")
	parentPID := flag.Int("parent-pid", 0, "exit when this process disappears (0 = never)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return
	}
	log.SetFlags(log.Ltime)
	log.SetOutput(os.Stderr)

	dir := *dataDir
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil || base == "" {
			base = "."
		}
		dir = filepath.Join(base, "guiliu-downloader")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatalf("guiliu: cannot create data directory %s: %v", dir, err)
	}

	settings, err := config.Load(dir)
	if err != nil {
		log.Fatalf("guiliu: cannot load settings: %v", err)
	}
	mgr, err := download.NewManager(settings, dir)
	if err != nil {
		log.Fatalf("guiliu: cannot start download manager: %v", err)
	}

	token, err := newToken()
	if err != nil {
		log.Fatalf("guiliu: cannot generate token: %v", err)
	}

	var once sync.Once
	done := make(chan struct{})
	stop := func() { once.Do(func() { close(done) }) }

	srv := api.New(mgr, settings, token, version.Version, stop)
	port, err := srv.Start()
	if err != nil {
		log.Fatalf("guiliu: cannot start api server: %v", err)
	}

	// The extension port is optional: another instance may already hold it, and
	// the app works fine without it (clipboard watching covers the same need).
	if err := srv.StartIngest(api.IngestPort); err != nil {
		log.Printf("guiliu: ingest port %d is taken, browser hand-off disabled for this instance: %v", api.IngestPort, err)
	}
	if err := srv.StartRemote(); err != nil {
		log.Printf("guiliu: remote download unavailable: %v", err)
	}

	// The handshake line is the only thing written to stdout; logs go to stderr.
	fmt.Printf("GLD_READY %d %s\n", port, token)
	_ = os.Stdout.Sync()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		stop()
	}()
	if *parentPID > 0 {
		go procwatch.Watch(*parentPID, stop)
	}

	<-done
	log.Printf("guiliu: shutting down")
	mgr.Close()
	srv.Stop()
}

func newToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

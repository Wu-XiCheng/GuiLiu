// Package bittorrent wraps a single anacrolix/torrent client.
//
// The client is created lazily: its DHT node, listen socket and piece
// bookkeeping cost real memory, so an install that only ever downloads HTTP
// never pays for it.
package bittorrent

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"guiliu/engine/internal/config"
)

// Client owns the underlying torrent client and the directories it writes to.
type Client struct {
	// dataDir is read at start-up because the user may change the download
	// folder while the app runs; the client is created lazily so the newest
	// value wins.
	dataDir func() string
	metaDir string // where .torrent copies are kept
	network func() config.BTNetwork
	proxy   func(*http.Request) (*url.URL, error)

	mu            sync.Mutex
	cl            *torrent.Client
	listen        NetworkStatus
	stopNodeCache func()
}

// New returns a client that stores payload under dataDir() and bookkeeping
// under metaDir. Nothing is started until the first Add call.
func New(dataDir func() string, metaDir string) *Client {
	return NewWithNetwork(dataDir, metaDir, config.DefaultBTNetwork)
}

func NewWithNetwork(dataDir func() string, metaDir string, network func() config.BTNetwork) *Client {
	return NewWithNetworkAndProxy(dataDir, metaDir, network, http.ProxyFromEnvironment)
}

func NewWithNetworkAndProxy(dataDir func() string, metaDir string, network func() config.BTNetwork, proxy func(*http.Request) (*url.URL, error)) *Client {
	return &Client{dataDir: dataDir, metaDir: metaDir, network: network, proxy: proxy}
}

// DataDir reports the directory torrent payload lands in.
func (c *Client) DataDir() string {
	if c.dataDir == nil {
		return ""
	}
	return c.dataDir()
}

// handle returns the underlying client, creating it on first use.
func (c *Client) handle() (*torrent.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cl != nil {
		return c.cl, nil
	}
	dir := c.DataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare torrent data dir: %w", err)
	}
	if err := os.MkdirAll(c.metaDir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare torrent meta dir: %w", err)
	}

	cl, status, err := startNetworkWithProxy(dir, c.network(), c.proxy)
	if err != nil {
		return nil, fmt.Errorf("start bittorrent client: %w", err)
	}
	c.listen = status
	c.cl = cl
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.loadDHTNodes(cl)
	go func() {
		defer close(done)
		c.keepDHTNodes(ctx, cl)
	}()
	c.stopNodeCache = func() { cancel(); <-done }
	return cl, nil
}

// AddMetainfo adds a torrent with verified metadata already in memory.
func (c *Client) AddMetainfo(meta *metainfo.MetaInfo) (*torrent.Torrent, error) {
	cl, err := c.handle()
	if err != nil {
		return nil, err
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(meta)
	if err != nil {
		return nil, err
	}
	return addDownloadTorrent(cl, spec)
}

// AddMagnet registers a magnet link and returns its torrent handle. The
// metadata may still be missing; check GotInfo.
func (c *Client) AddMagnet(uri string) (*torrent.Torrent, error) {
	cl, err := c.handle()
	if err != nil {
		return nil, err
	}
	spec, err := torrent.TorrentSpecFromMagnetUri(uri)
	if err != nil {
		return nil, fmt.Errorf("parse magnet: %w", err)
	}
	t, err := addDownloadTorrent(cl, spec)
	if err != nil {
		return nil, fmt.Errorf("add magnet: %w", err)
	}
	return t, nil
}

// AddSeedBytes loads a .torrent file from memory. The file is also kept under
// metaDir so a paused task can be resumed after a restart without the user
// having to pick it again.
func (c *Client) AddSeedBytes(name string, data []byte) (*torrent.Torrent, error) {
	path, err := c.StoreSeed(name, data)
	if err != nil {
		return nil, err
	}
	return c.AddSeedFile(path)
}

// AddSeedFile loads a .torrent already on disk (used when resuming).
func (c *Client) AddSeedFile(path string) (*torrent.Torrent, error) {
	cl, err := c.handle()
	if err != nil {
		return nil, err
	}
	meta, err := metainfo.LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("load torrent file: %w", err)
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(meta)
	if err != nil {
		return nil, err
	}
	return addDownloadTorrent(cl, spec)
}

func addDownloadTorrent(cl *torrent.Client, spec *torrent.TorrentSpec) (*torrent.Torrent, error) {
	spec.DisallowDataUpload = true
	t, _, err := cl.AddTorrentSpec(spec)
	return t, err
}

// AddPeers dials the given host:port endpoints. Manual peers are how a task
// gets moving when the swarm has no reachable tracker and DHT cannot find it.
// Malformed addresses are skipped rather than failing the whole task.
func (c *Client) AddPeers(t *torrent.Torrent, addrs []string) {
	if t == nil || len(addrs) == 0 {
		return
	}
	infos := make([]torrent.PeerInfo, 0, len(addrs))
	for _, raw := range addrs {
		addr, err := netip.ParseAddrPort(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		infos = append(infos, torrent.PeerInfo{Addr: addr})
	}
	if len(infos) > 0 {
		t.AddPeers(infos)
	}
}

// RefreshDHT supplements the library's long-lived searches when a transfer
// has stalled. Each extra announce is bounded and tied to the job lifetime.
func (c *Client) RefreshDHT(ctx context.Context, t *torrent.Torrent) {
	if ctx.Err() != nil || t == nil {
		return
	}
	c.mu.Lock()
	cl := c.cl
	c.mu.Unlock()
	if cl == nil {
		return
	}
	for _, server := range cl.DhtServers() {
		go func() {
			if info := t.Info(); ctx.Err() != nil || (info != nil && info.Private != nil && *info.Private) {
				return
			}
			done, stop, err := t.AnnounceToDht(server)
			if err != nil {
				return
			}
			defer stop()
			timer := time.NewTimer(30 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
			case <-t.Closed():
			case <-done:
			case <-timer.C:
			}
		}()
	}
}

// StoreSeed keeps an uploaded .torrent under metaDir, keyed by info hash, so a
// paused task can be resumed after a restart without the user picking it again.
func (c *Client) StoreSeed(name string, data []byte) (string, error) {
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("parse torrent file: %w", err)
	}
	if err := os.MkdirAll(c.metaDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare torrent meta dir: %w", err)
	}
	path := filepath.Join(c.metaDir, mi.HashInfoBytes().HexString()+".torrent")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("store torrent file: %w", err)
	}
	return path, nil
}

// SeedPath reports where a stored .torrent lives for the given info hash.
func (c *Client) SeedPath(infoHash string) string {
	return filepath.Join(c.metaDir, infoHash+".torrent")
}

// Close shuts the client down; it is safe to call on a client that never ran.
func (c *Client) Close() {
	c.mu.Lock()
	cl := c.cl
	stopNodeCache := c.stopNodeCache
	c.cl = nil
	c.stopNodeCache = nil
	c.mu.Unlock()
	if cl != nil {
		stopNodeCache()
		cl.Close()
	}
}

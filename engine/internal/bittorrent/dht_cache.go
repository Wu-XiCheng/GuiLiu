package bittorrent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
)

func (c *Client) dhtCachePath(server torrent.DhtServer) string {
	host, _, _ := net.SplitHostPort(server.Addr().String())
	if net.ParseIP(host).To4() != nil {
		return filepath.Join(c.metaDir, "dht4.nodes")
	}
	return filepath.Join(c.metaDir, "dht6.nodes")
}

func (c *Client) loadDHTNodes(cl *torrent.Client) {
	for _, server := range cl.DhtServers() {
		if d, ok := server.(torrent.AnacrolixDhtServerWrapper); ok {
			path := c.dhtCachePath(server)
			if file, err := os.Stat(path); err == nil && file.Size() <= (128<<10) && time.Since(file.ModTime()) <= 7*24*time.Hour {
				nodes, err := dht.ReadNodesFromFile(path)
				if err != nil {
					continue
				}
				// Responding nodes populate the routing table. Stale entries cannot
				// suppress the normal DNS bootstrap by filling the table at startup.
				for _, node := range nodes[:min(16, len(nodes))] {
					go d.Ping(node.Addr.UDP())
				}
			}
		}
	}
}

func (c *Client) saveDHTNodes(cl *torrent.Client) {
	for _, server := range cl.DhtServers() {
		d, ok := server.(torrent.AnacrolixDhtServerWrapper)
		if !ok {
			continue
		}
		nodes := d.Nodes()
		if len(nodes) == 0 {
			continue
		}
		path := c.dhtCachePath(server)
		temp := path + ".tmp"
		if dht.WriteNodesToFile(nodes, temp) == nil {
			_ = os.Rename(temp, path)
		}
		_ = os.Remove(temp)
	}
}

func (c *Client) keepDHTNodes(ctx context.Context, cl *torrent.Client) {
	// Keep a warm routing table even when the desktop process is stopped abruptly.
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.saveDHTNodes(cl)
		case <-ctx.Done():
			c.saveDHTNodes(cl)
			return
		}
	}
}

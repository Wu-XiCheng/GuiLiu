package bittorrent

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2/krpc"
	"guiliu/engine/internal/config"
)

func TestBTRebindsWhenPreferredPortIsBusy(t *testing.T) {
	occupied, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	cl, status, err := startNetwork(t.TempDir(), config.BTNetwork{Port: port, DisableIPv6: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if status.Port == 0 || status.Port == port || !status.FallbackPort || status.IPv6 {
		t.Fatalf("unexpected fallback listener: %+v", status)
	}
}

func TestDHTWarmStartUsesCachedNodes(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "meta")
	newClient := func() *Client {
		return NewWithNetwork(func() string { return filepath.Join(root, "downloads") }, cache, func() config.BTNetwork {
			return config.BTNetwork{DisableIPv6: true}
		})
	}
	first := newClient()
	cl, err := first.handle()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if len(cl.DhtServers()) == 0 {
		t.Fatal("IPv4 DHT listener missing")
	}
	neighbor, _, err := startNetwork(t.TempDir(), config.BTNetwork{DisableIPv6: true})
	if err != nil {
		t.Fatal(err)
	}
	defer neighbor.Close()
	node := krpc.NodeInfo{ID: neighbor.DhtServers()[0].ID(), Addr: krpc.NodeAddr{IP: net.IPv4(127, 0, 0, 1), Port: neighbor.LocalPort()}}
	if err := cl.DhtServers()[0].AddNode(node); err != nil {
		t.Fatal(err)
	}
	first.Close()
	if info, err := os.Stat(filepath.Join(cache, "dht4.nodes")); err != nil || info.Size() == 0 {
		t.Fatalf("cached DHT table missing: %v", err)
	}
	second := newClient()
	defer second.Close()
	if _, err := second.handle(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(4 * time.Second); second.NetworkStatus().DHTNodes == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("second client did not find the live cached DHT node")
		}
	}
}

package bittorrent

import (
	"fmt"
	"net"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"
	"guiliu/engine/internal/config"
)

type NetworkStatus struct {
	Port         int  `json:"port"`
	IPv6         bool `json:"ipv6"`
	PortMapping  bool `json:"portMapping"`
	FallbackPort bool `json:"fallbackPort"`
	DHTNodes     int  `json:"dhtNodes"`
}

func (c *Client) NetworkStatus() NetworkStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cl == nil {
		return NetworkStatus{}
	}
	status := c.listen
	for _, server := range c.cl.DhtServers() {
		if d, ok := server.(torrent.AnacrolixDhtServerWrapper); ok {
			status.DHTNodes += d.NumNodes()
		}
	}
	return status
}

func startNetwork(dir string, config config.BTNetwork) (*torrent.Client, NetworkStatus, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dir
	cfg.Seed = true
	cfg.UploadRateLimiter = rate.NewLimiter(256*1024, 32*1024)
	cfg.NoDefaultPortForwarding = !config.PortMapping
	cfg.UpnpID = "GuiLiu BT"
	cfg.EstablishedConnsPerTorrent = 80
	cfg.HalfOpenConnsPerTorrent = 40
	cfg.TotalHalfOpenConns = 120

	var err error
	for _, port := range []int{config.Port, 0} {
		cfg.ListenPort = port
		cfg.DisableIPv6 = config.DisableIPv6
		for {
			var cl *torrent.Client
			cl, err = torrent.NewClient(cfg)
			if err == nil {
				status := NetworkStatus{Port: cl.LocalPort(), PortMapping: config.PortMapping}
				status.FallbackPort = config.Port != 0 && status.Port != config.Port
				for _, addr := range cl.ListenAddrs() {
					switch a := addr.(type) {
					case *net.TCPAddr:
						status.IPv6 = status.IPv6 || a.IP.To4() == nil && a.IP.To16() != nil
					case *net.UDPAddr:
						status.IPv6 = status.IPv6 || a.IP.To4() == nil && a.IP.To16() != nil
					}
				}
				return cl, status, nil
			}
			if cfg.DisableIPv6 {
				break
			}
			cfg.DisableIPv6 = true
		}
		if config.Port == 0 {
			break
		}
	}
	return nil, NetworkStatus{}, fmt.Errorf("cannot bind BT sockets: %w", err)
}

package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const MaxTrackers = 128

// Trackers validates supplemental HTTP(S) and UDP announce URLs and preserves order.
func Trackers(values []string) ([]string, error) {
	var result []string
	seen := make(map[string]bool)
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		u, err := url.Parse(value)
		if len(value) > 2048 || err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(value, " \t\r\n") ||
			(u.Scheme != "http" && u.Scheme != "https" && (u.Scheme != "udp" || u.Port() == "")) {
			return nil, fmt.Errorf("第 %d 个 Tracker 地址格式无效", len(result)+1)
		}
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			if err != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("第 %d 个 Tracker 端口无效", len(result)+1)
			}
		}
		if len(result) == MaxTrackers {
			return nil, fmt.Errorf("最多设置 %d 个 Tracker", MaxTrackers)
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, nil
}

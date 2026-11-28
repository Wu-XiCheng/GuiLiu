package download

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// fileNameFromURL derives a display name from the final URL path.
func fileNameFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "download"
	}
	base := filepath.Base(u.Path)
	if base == "." || base == "/" || base == "" {
		return "download"
	}
	if decoded, err := url.PathUnescape(base); err == nil {
		base = decoded
	}
	return sanitizeFileName(base)
}

// parseContentDisposition extracts a filename from a Content-Disposition header.
// RFC 5987 form (filename*=UTF-8”...) wins over the plain filename parameter.
func parseContentDisposition(v string) (string, bool) {
	if v == "" {
		return "", false
	}
	parts := splitParams(v)
	for _, p := range parts {
		key, val, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if key == "filename*" {
			if name, ok := decodeRFC5987(val); ok && name != "" {
				return sanitizeFileName(name), true
			}
		}
	}
	for _, p := range parts {
		key, val, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		if strings.ToLower(strings.TrimSpace(key)) != "filename" {
			continue
		}
		val = strings.TrimSpace(val)
		val = strings.Trim(val, `"`)
		if val != "" {
			return sanitizeFileName(val), true
		}
	}
	return "", false
}

// splitParams splits a header value on semicolons outside quoted strings.
func splitParams(v string) []string {
	var out []string
	var b strings.Builder
	inQuote := false
	for _, r := range v {
		switch r {
		case '"':
			inQuote = !inQuote
			b.WriteRune(r)
		case ';':
			if inQuote {
				b.WriteRune(r)
			} else {
				out = append(out, strings.TrimSpace(b.String()))
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		out = append(out, s)
	}
	return out
}

func decodeRFC5987(v string) (string, bool) {
	// charset'lang'percent-encoded
	first := strings.IndexByte(v, '\'')
	second := -1
	if first >= 0 {
		if i := strings.IndexByte(v[first+1:], '\''); i >= 0 {
			second = first + 1 + i
		}
	}
	if second < 0 {
		return "", false
	}
	payload := v[second+1:]
	decoded, err := url.PathUnescape(payload)
	if err != nil {
		return "", false
	}
	return decoded, true
}

// sanitizeFileName makes a remote name safe on Windows and other platforms.
func sanitizeFileName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f:
			return -1
		case strings.ContainsRune(`<>:"/\|?*`, r):
			return '_'
		default:
			return r
		}
	}, name)
	name = strings.TrimRight(name, " .")
	if name == "" {
		name = "download"
	}
	// Reserved DOS device names are not usable as files, even with extensions.
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		name = "_" + name
	}
	if len(name) > 180 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		keep := 180 - len(ext)
		if keep < 1 {
			keep = 1
		}
		runes := []rune(name)
		if len(runes) > keep {
			name = string(runes[:keep]) + ext
		}
	}
	return name
}

// uniquePath returns dir/name, or dir/name (n) when that already exists.
func uniquePath(dir, name string) string {
	candidate := filepath.Join(dir, name)
	if !exists(candidate) {
		return candidate
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if !exists(candidate) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, os.Getpid(), ext))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func reservePath(dir, name string) (string, error) {
	for range 16 {
		path := uniquePath(dir, name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", errors.New("无法分配新的文件名")
}

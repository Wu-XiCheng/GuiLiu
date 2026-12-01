package download

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jlaffaye/ftp"
)

func ftpURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "ftp" && u.Scheme != "ftps") || u.Hostname() == "" ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		u.Path == "" || strings.HasSuffix(u.Path, "/") || strings.ContainsAny(u.Path, "\r\n\x00") {
		return nil, errors.New("请输入 FTP/FTPS 文件地址，登录信息请单独配置")
	}
	return u, nil
}

func (m *Manager) createFTP(raw, dir, name, priority string, plan Plan) (JobView, error) {
	u, err := ftpURL(raw)
	if err != nil {
		return JobView{}, err
	}
	dir, automatic, err := m.transferDirectory(dir)
	if err != nil {
		return JobView{}, err
	}
	j := newJob(m, u.String(), dir, strings.TrimSpace(name), 1)
	j.kind, j.dirAuto, j.priority = KindFTP, automatic, normalizePriority(priority)
	return m.addPlanned(j, plan), nil
}

// Closing both the control and passive data sockets unblocks library calls
// promptly when the user pauses or cancels the job.
type ftpConn struct {
	net.Conn
	stop func() bool
}

func (c *ftpConn) Read(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	return c.Conn.Read(b)
}

func (c *ftpConn) Write(b []byte) (int, error) {
	_ = c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return c.Conn.Write(b)
}

func (c *ftpConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func (m *Manager) openFTP(ctx context.Context, u *url.URL) (*ftp.ServerConn, error) {
	var tlsConfig *tls.Config
	if u.Scheme == "ftps" {
		tlsConfig = &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
	}
	server, err := dialFTP(ctx, u, tlsConfig)
	if err != nil {
		return nil, err
	}
	username, password := "anonymous", "anonymous@"
	if entry, ok := m.siteLogins.Get(u); ok {
		username, password = entry.Username, entry.Secret
	}
	if err := server.Login(username, password); err != nil {
		_ = server.Quit()
		return nil, errors.New("FTP 登录失败，请检查站点登录设置")
	}
	return server, nil
}

func dialFTP(ctx context.Context, u *url.URL, tlsConfig *tls.Config) (*ftp.ServerConn, error) {
	port := u.Port()
	if port == "" {
		port = "21"
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	var controlHost string
	dial := func(network, address string) (net.Conn, error) {
		dataConnection := controlHost != ""
		if dataConnection {
			_, savedPort, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			address = net.JoinHostPort(controlHost, savedPort)
		}
		raw, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		controlHost = raw.RemoteAddr().(*net.TCPAddr).IP.String()
		conn := &ftpConn{Conn: raw}
		conn.stop = context.AfterFunc(ctx, func() { _ = raw.Close() })
		if dataConnection && tlsConfig != nil {
			return tls.Client(conn, tlsConfig), nil
		}
		return conn, nil
	}
	options := []ftp.DialOption{ftp.DialWithDialFunc(dial), ftp.DialWithShutTimeout(10 * time.Second)}
	if tlsConfig != nil {
		options = append(options, ftp.DialWithExplicitTLS(tlsConfig))
	}
	return ftp.Dial(net.JoinHostPort(u.Hostname(), port), options...)
}

func (j *Job) ftpTransfer() error {
	u, err := ftpURL(j.URL)
	if err != nil {
		return err
	}
	server, err := j.mgr.openFTP(j.ctx, u)
	if err != nil {
		return err
	}
	defer server.Quit()
	size, err := server.FileSize(u.Path)
	if err != nil || size < 0 {
		return errors.New("FTP 服务器未提供有效的文件大小")
	}
	var modified string
	if stamp, err := server.GetTime(u.Path); err == nil {
		modified = stamp.Format(time.RFC3339Nano)
	}

	filePath, offset, err := j.prepareFTP(u, size, modified)
	if err != nil {
		return err
	}
	j.saveState()
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != offset {
		offset = 0
	}

	data, err := server.RetrFrom(u.Path, uint64(offset))
	if err != nil && offset > 0 && j.ctx.Err() == nil {
		offset = 0
		data, err = server.Retr(u.Path)
	}
	if err != nil {
		return err
	}
	defer data.Close()
	if err := file.Truncate(offset); err != nil {
		return err
	}

	done := &atomic.Int64{}
	done.Store(offset)
	j.mu.Lock()
	j.segments, j.segDone = []Segment{{Start: 0, End: size - 1, Done: offset}}, []*atomic.Int64{done}
	j.mu.Unlock()
	j.setStatus(StatusDownloading)
	stopFlush := make(chan struct{})
	defer close(stopFlush)
	go j.flushLoop(stopFlush)
	writer := offsetWriter{file: file, off: offset, done: done, job: j}
	buffer := bufPool.Get().(*[]byte)
	defer bufPool.Put(buffer)
	reader := io.LimitReader(data, size-offset+1)
	for {
		n, readErr := reader.Read(*buffer)
		if n > 0 {
			if int64(n)+done.Load() > size {
				return errors.New("FTP 文件大小在传输中发生变化")
			}
			if _, err := writer.Write((*buffer)[:n]); err != nil {
				return err
			}
			if err := j.mgr.limiter.Wait(j.ctx, n); err != nil {
				return err
			}
			if site := j.mgr.siteLimiter(j.URL); site != nil {
				if err := site.Wait(j.ctx, n); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if err := data.Close(); err != nil {
		return err
	}
	if done.Load() != size {
		return io.ErrUnexpectedEOF
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

func (j *Job) prepareFTP(u *url.URL, size int64, modified string) (string, int64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	offset := int64(0)
	if j.path != "" && j.totalSize == size && modified != "" && j.lastModified == modified &&
		j.checksum != "mismatch" && len(j.segments) == 1 {
		offset = min(j.segments[0].Done, size)
	}
	if j.path == "" {
		name := j.fileName
		if name == "" {
			name = fileNameFromURL(j.URL)
		}
		name = sanitizeFileName(name)
		dir := j.dir
		if j.dirAuto {
			if sub := j.mgr.categorySubdir(name); sub != "" {
				dir = filepath.Join(dir, sub)
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", 0, err
		}
		path, err := reservePath(dir, name)
		if err != nil {
			return "", 0, err
		}
		j.dir, j.fileName, j.path = dir, filepath.Base(path), path
	}
	j.finalURL, j.totalSize, j.lastModified = u.String(), size, modified
	j.supportsRange = modified != ""
	j.segments, j.segDone = []Segment{{Start: 0, End: size - 1, Done: offset}}, nil
	return j.path, offset, nil
}

func (j *Job) executeFTP() {
	if err := j.ftpTransfer(); err != nil {
		if j.ctx.Err() == nil {
			j.fail(fmt.Errorf("FTP: %w", err))
		}
		return
	}
	j.finish()
}

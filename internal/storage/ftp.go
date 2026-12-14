package storage

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jlaffaye/ftp"
)

// FTPConfig configures an FTP or FTPS provider.
type FTPConfig struct {
	Address   string // host:port
	User      string
	Password  string
	BasePath  string // optional remote directory prefix
	TLS       bool   // explicit FTPS (AUTH TLS)
	Insecure  bool   // skip certificate verification (self-signed)
}

// FTP stores objects on an FTP/FTPS server. Connections are opened per
// operation because ftp.ServerConn is not concurrency safe.
type FTP struct {
	cfg FTPConfig
}

func NewFTP(cfg FTPConfig) (*FTP, error) {
	if cfg.Address == "" {
		return nil, errors.New("ftp storage: address required")
	}
	if cfg.User == "" {
		cfg.User = "anonymous"
	}
	return &FTP{cfg: cfg}, nil
}

func (f *FTP) Name() string {
	if f.cfg.TLS {
		return "ftps"
	}
	return "ftp"
}

func (f *FTP) Capabilities() Capabilities { return Capabilities{Read: true, Write: true} }

func (f *FTP) dial(ctx context.Context) (*ftp.ServerConn, error) {
	opts := []ftp.DialOption{
		ftp.DialWithContext(ctx),
		ftp.DialWithTimeout(30 * time.Second),
	}
	if f.cfg.TLS {
		opts = append(opts, ftp.DialWithExplicitTLS(&tls.Config{
			ServerName:         hostOnly(f.cfg.Address),
			InsecureSkipVerify: f.cfg.Insecure, //nolint:gosec // explicit opt-in
		}))
	}
	conn, err := ftp.Dial(f.cfg.Address, opts...)
	if err != nil {
		return nil, err
	}
	if err := conn.Login(f.cfg.User, f.cfg.Password); err != nil {
		conn.Quit()
		return nil, err
	}
	return conn, nil
}

func hostOnly(addr string) string {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[:i]
		}
	}
	return addr
}

func (f *FTP) remotePath(key string) (string, error) {
	if err := safeKey(key); err != nil {
		return "", err
	}
	p := key
	if f.cfg.BasePath != "" {
		p = trimSlash(f.cfg.BasePath) + "/" + key
	}
	return p, nil
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func ensureRemoteDir(conn *ftp.ServerConn, dir string) {
	if dir == "" || dir == "." || dir == "/" {
		return
	}
	cur := ""
	for _, part := range splitComponents(dir) {
		if part == "" {
			continue
		}
		cur += part
		_ = conn.MakeDir(cur) // exists is fine
		cur += "/"
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (f *FTP) Put(ctx context.Context, key string, r io.Reader, size int64) (*Metadata, error) {
	conn, err := f.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Quit()
	p, err := f.remotePath(key)
	if err != nil {
		return nil, err
	}
	if i := lastSlash(p); i > 0 {
		ensureRemoteDir(conn, p[:i])
	}
	h := sha256.New()
	cr := &countingReader{r: r}
	if err := conn.Stor(p, io.TeeReader(cr, h)); err != nil {
		return nil, err
	}
	if size >= 0 && cr.n != size {
		return nil, fmt.Errorf("ftp storage: source size %d does not match expected %d", cr.n, size)
	}
	return &Metadata{Key: key, Size: cr.n, SHA256: hex.EncodeToString(h.Sum(nil)), Modified: time.Now().UTC()}, nil
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

func (f *FTP) Get(ctx context.Context, key string) (io.ReadCloser, *Metadata, error) {
	conn, err := f.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	p, err := f.remotePath(key)
	if err != nil {
		conn.Quit()
		return nil, nil, err
	}
	resp, err := conn.Retr(p)
	if err != nil {
		conn.Quit()
		if isFTPNotFound(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	size, _ := conn.FileSize(p)
	return &ftpResponseCloser{Response: resp, conn: conn}, &Metadata{Key: key, Size: size}, nil
}

type ftpResponseCloser struct {
	*ftp.Response
	conn *ftp.ServerConn
}

func (c *ftpResponseCloser) Close() error {
	err := c.Response.Close()
	c.conn.Quit()
	return err
}

func isFTPNotFound(err error) bool {
	var pe interface{ Code() int }
	if errors.As(err, &pe) {
		return pe.Code() == 550
	}
	return false
}

func (f *FTP) Delete(ctx context.Context, key string) error {
	conn, err := f.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Quit()
	p, err := f.remotePath(key)
	if err != nil {
		return err
	}
	if err := conn.Delete(p); err != nil {
		if isFTPNotFound(err) {
			return nil
		}
		return err
	}
	return nil
}

func (f *FTP) Exists(ctx context.Context, key string) (bool, error) {
	conn, err := f.dial(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Quit()
	p, err := f.remotePath(key)
	if err != nil {
		return false, err
	}
	if _, err := conn.FileSize(p); err != nil {
		if isFTPNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
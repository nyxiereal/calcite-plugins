package control

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
)

const (
	dir      = ".isthmus"
	socket   = dir + "/control.sock"
	protocol = 1
	maxFrame = 32768
	timeout  = 2 * time.Second
)

// The pack target sets this to the plugin version.
var version = "dev"

// Version returns the running bridge version, even during a plugin upgrade.
func Version() string { return version }

type request struct {
	Type     string
	Protocol int
	Version  string
	Settings Settings
	Secret   string
	Force    bool
}

type status struct {
	KeepSettings bool
	Protocol     int
	Version      string
	Players      int
	Draining     bool
	Logs         []string
}

func listen() (*net.UnixListener, *os.File, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, nil, errors.New("unsafe bridge directory")
	}
	f, err := os.OpenFile(dir+"/bridge.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	if info, err = f.Stat(); err == nil && !info.Mode().IsRegular() {
		err = errors.New("unsafe bridge lock")
	}
	if err != nil {
		return nil, nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, nil, err
	}
	// Only the lock owner may replace a stale socket.
	info, err = os.Lstat(socket)
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			err = errors.New("unsafe control socket path")
		} else {
			err = os.Remove(socket)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	return l, f, err
}

func trusted(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = raw.Control(func(fd uintptr) {
		cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		ok = e == nil && cred.Uid == uint32(os.Geteuid())
	})
	return err == nil && ok
}

func read(r io.Reader) (request, bool) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return request{}, false
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > maxFrame {
		return request{}, false
	}
	data := make([]byte, n)
	var req request
	_, err := io.ReadFull(r, data)
	if err != nil || json.Unmarshal(data, &req) != nil {
		return request{}, false
	}
	return req, true
}

func write(w io.Writer, s status) bool {
	data, err := json.Marshal(s)
	if err != nil || len(data) > maxFrame {
		return false
	}
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	_, err = w.Write(append(frame, data...))
	return err == nil
}

type controller struct {
	*Bridge
	until  time.Time
	start  func(Settings)
	cancel context.CancelCauseFunc
}

// Each plugin holds its connection until unload. A malformed or idle peer
// cannot renew the grace period.
func (c *controller) session(conn *net.UnixConn) (stop bool) {
	defer conn.Close()
	if !trusted(conn) {
		return false
	}
	configured := false
	for first := true; ; first = false {
		deadline := time.Now().Add(timeout)
		if deadline.After(c.until) {
			deadline = c.until
		}
		if conn.SetDeadline(deadline) != nil {
			return false
		}
		r, ok := read(conn)
		if !ok {
			return false
		}
		if first {
			if r.Type != "hello" || r.Protocol != protocol || !write(conn, status{Protocol: protocol, Version: version, KeepSettings: c.start == nil}) {
				return false
			}
			continue
		}
		switch r.Type {
		case "stop":
			return true
		case "settings":
			r.Settings.VelocitySecret = r.Secret
			if configured || r.Version == "" || !r.Settings.valid() {
				return false
			}
			r.Settings.defaultMemory()
			debug.SetMemoryLimit(int64(r.Settings.MemoryLimitMiB) << 20)
			c.update(r.Settings, r.Version != version)
			if c.start != nil && r.Version == version {
				c.start(c.Settings())
				c.start = nil
			}
			configured = true
		case "beat":
			// A replacement plugin with invalid settings can keep an already
			// configured listener alive without changing it or forcing an upgrade.
			if !configured {
				if c.start != nil {
					return false
				}
				c.mu.Lock()
				c.draining = false
				c.mu.Unlock()
			}
		default:
			return false
		}
		c.until = time.Now().Add(time.Duration(c.Settings().GraceSeconds) * time.Second)
		s := c.status()
		stop = configured && s.Draining && (s.Players == 0 || r.Force)
		written := write(conn, s)
		if stop && r.Force && c.cancel != nil {
			c.cancel(ErrUpgrade)
		}
		if !written || stop {
			return stop
		}
	}
}

// Run owns the singleton lock until serve returns or its five-second shutdown
// budget expires. The plugin starts the binary in Calcite's working directory.
func Run(parent context.Context, serve func(context.Context, Settings, *Bridge) error) error {
	l, lock, err := listen()
	if err != nil {
		return err
	}
	defer lock.Close()
	defer l.Close()
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	closeListener := context.AfterFunc(ctx, func() { l.Close() })
	defer closeListener()
	done := make(chan error, 1)
	b := &Bridge{lines: make(chan string, 64)}
	go b.guardMemory(ctx)
	var originalSecret string
	c := controller{Bridge: b, cancel: cancel, until: time.Now().Add(60 * time.Second), start: func(s Settings) {
		originalSecret = s.VelocitySecret
		go func() { done <- serve(ctx, s, b); cancel(nil) }()
	}}
	for ctx.Err() == nil && time.Now().Before(c.until) {
		if err = l.SetDeadline(c.until); err != nil {
			break
		}
		var conn *net.UnixConn
		conn, err = l.AcceptUnix()
		if err != nil {
			break
		}
		interrupt := context.AfterFunc(ctx, func() { conn.Close() })
		stop := c.session(conn)
		interrupt()
		if stop {
			break
		}
	}
	cancel(nil)
	if c.start == nil {
		select {
		case serveErr := <-done:
			if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
				message := serveErr.Error()
				for _, secret := range []string{originalSecret, b.Settings().VelocitySecret} {
					if secret != "" {
						message = strings.ReplaceAll(message, secret, "[redacted]")
					}
				}
				return fmt.Errorf("bridge service failed: %s", message)
			}
		case <-time.After(5 * time.Second):
			return errors.New("bridge shutdown timed out")
		}
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
		return nil
	}
	return err
}

package control

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func defaults() Settings {
	return Settings{JavaAddress: "127.0.0.1:27300", VelocitySecret: "dummy-secret", Bind: "127.0.0.1", Port: 19132, ViewDistance: 8, PlayerLimit: 8, GraceSeconds: 5}
}

func TestSettings(t *testing.T) {
	s := defaults()
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("settings", "value", s)
	data, err := json.Marshal(s)
	if err != nil || strings.Contains(fmt.Sprintf("%+v %#v %s %s", s, s, data, buf.String()), s.VelocitySecret) {
		t.Fatal("settings exposed a secret")
	}
	s.Unverified = true
	if !s.valid() {
		t.Fatal("loopback tests rejected")
	}
	s.Bind = "0.0.0.0"
	if s.valid() {
		t.Fatal("unverified wildcard accepted")
	}
}

func TestRoofSettingRequiresRestart(t *testing.T) {
	b := &Bridge{lines: make(chan string, 1)}
	s := defaults()
	s.NetherRoofWorkaround = true
	b.update(s, false)
	if !b.Settings().NetherRoofWorkaround || len(b.status().Logs) != 0 {
		t.Fatal("initial Nether roof setting did not take effect")
	}
	b.update(defaults(), false)
	if !b.Settings().NetherRoofWorkaround || len(b.status().Logs) != 1 {
		t.Fatal("reload changed the Nether dimension or failed to report the pending setting")
	}
}

func TestBoundedLogsAndAdmissions(t *testing.T) {
	b := &Bridge{settings: defaults(), lines: make(chan string, 2)}
	b.Log("\x1b\n\u202edummy-secret")
	b.Log(strings.Repeat("人", 200))
	var group sync.WaitGroup
	for range 100 {
		group.Go(func() { b.Admit(); b.Log("extra") })
	}
	group.Wait()
	s := b.status()
	if s.Players != 8 || len(s.Logs) != 3 || !strings.Contains(s.Logs[0], "100") || s.Logs[1] != "[redacted]" || len(s.Logs[2]) > 512 || !utf8.ValidString(s.Logs[2]) {
		t.Fatal("log queue or player limit failed")
	}
	for range 9 {
		b.Leave()
	}
	if b.Players() != 0 {
		t.Fatal("negative players")
	}
}

func TestRejectFrame(t *testing.T) {
	for _, data := range [][]byte{nil, {0, 0, 0, 0}, {0, 0, 0, 1, '{'}, {0, 0, 0, 3, '{', '}'}, binary.BigEndian.AppendUint32(nil, maxFrame+1)} {
		if _, ok := read(bytes.NewReader(data)); ok {
			t.Fatal("invalid frame accepted")
		}
	}
}

func privateDir(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestLockAndSymlinks(t *testing.T) {
	privateDir(t)
	if err := os.Symlink("../other", dir+"/bridge.lock"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listen(); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Remove(dir + "/bridge.lock"); err != nil {
		t.Fatal(err)
	}
	l, lock, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	defer l.Close()
	if _, _, err := listen(); err == nil {
		t.Fatal("duplicate listener")
	}
}

func rpc(t *testing.T, conn net.Conn, r request) status {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...)); err != nil {
		t.Fatal(err)
	}
	var size uint32
	if err = binary.Read(conn, binary.BigEndian, &size); err != nil || size > maxFrame {
		t.Fatal("bad response")
	}
	var s status
	if err = json.NewDecoder(io.LimitReader(conn, int64(size))).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestUpgrade(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			privateDir(t)
			l, lock, err := listen()
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			defer l.Close()
			plugin, err := net.Dial("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer plugin.Close()
			if err = plugin.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			bridge, err := l.AcceptUnix()
			if err != nil {
				t.Fatal(err)
			}
			b := &Bridge{settings: defaults(), lines: make(chan string, 8)}
			if !b.Admit() {
				t.Fatal("login")
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			c := controller{Bridge: b, cancel: cancel, until: time.Now().Add(5 * time.Second)}
			ended := make(chan bool, 1)
			go func() { ended <- c.session(bridge) }()
			if hello := rpc(t, plugin, request{Type: "hello", Protocol: protocol}); hello.Version != version {
				t.Fatal("handshake")
			}
			cfg := defaults()
			cfg.Unverified = true
			cfg.Relays = []string{"10.0.0.1/32"}
			cfg.ProxyProtocol = true
			cfg.LinkFile = "other"
			cfg.GlobalLinking = true
			cfg.Port++
			cfg.PlayerLimit = 5
			cfg.MOTD = "next"
			r := rpc(t, plugin, request{Type: "settings", Version: "new", Settings: cfg, Secret: "new-secret", Force: force})
			if !r.Draining || r.Players != 1 || len(r.Logs) == 0 {
				t.Fatal("did not drain")
			}
			now := b.Settings()
			if now.Unverified || now.ProxyProtocol || len(now.Relays) != 0 || now.GlobalLinking || now.LinkFile != "" || now.Port != 19132 || now.PlayerLimit != 5 || now.VelocitySecret != "new-secret" || now.MOTD != "next" {
				t.Fatal("settings refresh")
			}
			if !force {
				if !b.Admit() {
					t.Fatal("waiting upgrade blocked the next player")
				}
				if rpc(t, plugin, request{Type: "beat"}).Players != 2 {
					t.Fatal("dropped a player")
				}
				b.Leave()
				b.Leave()
				if b.Admit() {
					t.Fatal("admitted a player after reaching zero")
				}
				if rpc(t, plugin, request{Type: "beat"}).Players != 0 {
					t.Fatal("session retained")
				}
			}
			if !<-ended {
				t.Fatal("bridge did not stop")
			}
			if force && !errors.Is(context.Cause(ctx), ErrUpgrade) {
				t.Fatal("missing upgrade message")
			}
		})
	}
}

func TestKeepSettings(t *testing.T) {
	privateDir(t)
	l, lock, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	defer l.Close()
	plugin, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer plugin.Close()
	bridge, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{settings: defaults(), draining: true}
	c := controller{Bridge: b, until: time.Now().Add(time.Second)}
	done := make(chan bool, 1)
	go func() { done <- c.session(bridge) }()
	if !rpc(t, plugin, request{Type: "hello", Protocol: protocol}).KeepSettings {
		t.Fatal("cannot reuse settings")
	}
	if rpc(t, plugin, request{Type: "beat"}).Draining || b.Settings().VelocitySecret != defaults().VelocitySecret || !b.Admit() {
		t.Fatal("heartbeat changed listener")
	}
	b.Leave()
	plugin.Close()
	if <-done || time.Until(c.until) < 4*time.Second {
		t.Fatal("heartbeat did not renew grace")
	}
}

func TestMemoryAndRelayLimits(t *testing.T) {
	s := defaults()
	s.ProxyProtocol = true
	if s.valid() {
		t.Fatal("proxy without trusted relays")
	}
	s.Relays = []string{"10.0.0.1/32"}
	s.MemoryLimitMiB, s.MemoryCapMiB = 32, 32
	if s.valid() {
		t.Fatal("cap must exceed target")
	}
	s.MemoryCapMiB = 64
	if !s.valid() {
		t.Fatal("valid limits rejected")
	}
	if err := (&Bridge{settings: s}).checkMemory(64<<20, 0, false); err == nil || !strings.Contains(err.Error(), "memory_cap_mib") {
		t.Fatal("missing cap diagnostic")
	}
}

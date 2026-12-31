// Package control keeps one Bedrock listener alive across Calcite process changes.
package control

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

var ErrUpgrade = errors.New("Bedrock bridge upgrading. Please reconnect shortly.")

type Settings struct {
	GlobalLinking, ProxyProtocol bool
	NetherRoofWorkaround         bool
	LinkFile                     string
	Relays                       []string
	MemoryLimitMiB, MemoryCapMiB int
	JavaAddress                  string
	VelocitySecret               string `json:"-"`
	Bind                         string
	Port                         int
	Advertised                   []string
	TLSCert, TLSKey              string
	ViewDistance                 int
	MOTD                         string
	PlayerLimit, GraceSeconds    int
	Unverified                   bool
}

func (s Settings) String() string       { return "Bedrock settings [redacted]" }
func (s Settings) GoString() string     { return s.String() }
func (s Settings) LogValue() slog.Value { return slog.StringValue(s.String()) }

func (s Settings) valid() bool {
	bind, err := netip.ParseAddr(s.Bind)
	java, javaErr := netip.ParseAddrPort(s.JavaAddress)
	return (!s.ProxyProtocol || len(s.Relays) > 0) &&
		((s.MemoryLimitMiB == 0 && s.MemoryCapMiB == 0) || (s.MemoryLimitMiB >= 16 && s.MemoryCapMiB > s.MemoryLimitMiB && s.MemoryCapMiB <= 1<<32)) &&
		err == nil && bind.Zone() == "" && (!s.Unverified || bind.IsLoopback()) &&
		javaErr == nil && java.Port() > 0 && !java.Addr().IsUnspecified() &&
		s.VelocitySecret != "" && s.Port > 0 && s.Port <= 65535 &&
		(s.TLSCert == "") == (s.TLSKey == "") && s.ViewDistance >= 2 && s.ViewDistance <= 32 &&
		s.PlayerLimit >= 1 && s.PlayerLimit <= 10000 && s.GraceSeconds >= 5 && s.GraceSeconds <= 3600
}

type Bridge struct {
	mu            sync.RWMutex
	settings      Settings
	pendingCapMiB int
	players       int
	draining      bool
	lines         chan string
	dropped       atomic.Uint64
}

// Settings returns a snapshot for a new session. Listener settings stay fixed.
func (b *Bridge) Settings() Settings {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s := b.settings
	s.Advertised = slices.Clone(s.Advertised)
	s.Relays = slices.Clone(s.Relays)
	return s
}

// Players includes pending logins with a reserved slot.
func (b *Bridge) Players() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.players
}

// Admit reserves a slot before login. Pair each success with Leave.
func (b *Bridge) Admit() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if (b.draining && b.players == 0) || b.players >= b.settings.PlayerLimit {
		return false
	}
	b.players++
	return true
}

func (b *Bridge) Leave() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.players > 0 {
		b.players--
	}
}

// Log never waits for the plugin. A disconnected server receives a bounded backlog.
func (b *Bridge) Log(line string) {
	b.mu.RLock()
	secret := b.settings.VelocitySecret
	b.mu.RUnlock()
	if secret != "" {
		line = strings.ReplaceAll(line, secret, "[redacted]")
	}
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return -1
		}
		return r
	}, line)
	if len(line) > 512 {
		line = line[:512]
		for !utf8.ValidString(line) {
			line = line[:len(line)-1]
		}
	}
	select {
	case b.lines <- strings.Clone(line):
	default:
		b.dropped.Add(1)
	}
}

func (b *Bridge) update(s Settings, drain bool) {
	b.mu.Lock()
	old := b.settings
	pending := old.JavaAddress != "" && (old.Bind != s.Bind || old.Port != s.Port ||
		!slices.Equal(old.Advertised, s.Advertised) || old.TLSCert != s.TLSCert ||
		old.TLSKey != s.TLSKey || old.Unverified != s.Unverified ||
		old.NetherRoofWorkaround != s.NetherRoofWorkaround || old.ProxyProtocol != s.ProxyProtocol ||
		old.GlobalLinking != s.GlobalLinking || old.LinkFile != s.LinkFile || !slices.Equal(old.Relays, s.Relays))
	if pending {
		s.NetherRoofWorkaround = old.NetherRoofWorkaround
		s.ProxyProtocol = old.ProxyProtocol
		s.GlobalLinking, s.LinkFile, s.Relays = old.GlobalLinking, old.LinkFile, old.Relays
		s.Bind, s.Port, s.Advertised = old.Bind, old.Port, old.Advertised
		s.TLSCert, s.TLSKey, s.Unverified = old.TLSCert, old.TLSKey, old.Unverified
	}
	// Only the guard can lower an active cap, after reclaiming unused memory.
	b.pendingCapMiB = 0
	if s.MemoryCapMiB < old.MemoryCapMiB {
		b.pendingCapMiB = s.MemoryCapMiB
		s.MemoryCapMiB = old.MemoryCapMiB
	}
	b.settings = s
	b.draining = drain
	b.mu.Unlock()
	if pending {
		b.Log("Restart the bridge to apply changes to the listener, account linking, relays or Nether roof workaround.")
	}
}

func (b *Bridge) status() status {
	b.mu.RLock()
	s := status{Protocol: protocol, Version: version, Players: b.players, Draining: b.draining}
	b.mu.RUnlock()
	if n := b.dropped.Swap(0); n != 0 {
		s.Logs = append(s.Logs, fmt.Sprintf("Dropped %d bridge log lines", n))
	}
	for len(s.Logs) < 8 {
		select {
		case line := <-b.lines:
			s.Logs = append(s.Logs, line)
		default:
			return s
		}
	}
	return s
}

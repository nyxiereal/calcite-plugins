package bedrock

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

func addressGroup(ip netip.Addr) netip.Addr {
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return ip
}

func (cfg Config) relay(ip netip.Addr) bool {
	for _, prefix := range cfg.Relays {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func (cfg Config) sharedRelay(ip netip.Addr) bool {
	return !cfg.ProxyProtocol && cfg.relay(ip)
}

type httpListener struct {
	net.Listener
	cfg  Config
	mu   sync.Mutex
	seq  uint64
	open map[*httpConn]uint64
}

type httpConn struct {
	net.Conn
	parent *httpListener
	ip     netip.Addr
	proxy  bool
	source netip.Addr
	relay  bool
	opened time.Time
	active atomic.Bool
}

// Evict the oldest incomplete request when full. A relay may carry every player.
func (l *httpListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	ip := raw.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()
	relay := l.cfg.relay(ip)
	c := &httpConn{Conn: raw, parent: l, ip: ip, relay: relay, proxy: relay && l.cfg.ProxyProtocol, opened: time.Now()}
	if victim := l.admit(c); victim != nil {
		_ = victim.Close()
	}
	return c, nil
}

// Reserve 32 of 128 slots for direct traffic. A new connection can replace
// only an idle peer from its own address group or an old, unidentified relay.
func (l *httpListener) admit(c *httpConn) *httpConn {
	l.mu.Lock()
	defer l.mu.Unlock()
	var oldest *httpConn
	count, relayed := 0, 0
	for conn, n := range l.open {
		if conn.relay {
			relayed++
		}
		if conn.source.IsValid() || conn.relay != c.relay || addressGroup(conn.ip) != addressGroup(c.ip) {
			continue
		}
		count++
		if !conn.active.Load() && (oldest == nil || n < l.open[oldest]) {
			oldest = conn
		}
	}
	var victim *httpConn
	if len(l.open) >= 128 || c.relay && relayed >= 96 || !c.relay && count >= l.cfg.perIP() {
		if oldest == nil || c.relay && time.Since(oldest.opened) < 250*time.Millisecond {
			return c
		}
		victim = oldest
	}
	l.seq++
	l.open[c] = l.seq
	return victim
}

func (cfg Config) perIP() int { return max(16, min(cfg.MaxPending, cfg.MaxPendingPerIP)) }

func (c *httpConn) claim(ip netip.Addr) bool {
	l := c.parent
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.open[c]; !ok {
		return false
	}
	group := addressGroup(ip)
	count := 0
	for other := range l.open {
		if other == c {
			continue
		}
		addr := other.ip
		if other.source.IsValid() {
			addr = other.source
		} else if other.relay {
			continue
		}
		if addressGroup(addr) == group {
			count++
		}
	}
	if count >= l.cfg.perIP() {
		return false
	}
	c.source = ip
	return true
}

func (c *httpConn) Close() error {
	c.parent.mu.Lock()
	delete(c.parent.open, c)
	c.parent.mu.Unlock()
	return c.Conn.Close()
}

type httpConnKey struct{}

func connectionContext(ctx context.Context, conn net.Conn) context.Context {
	if tlsConn, ok := conn.(*tls.Conn); ok {
		conn = tlsConn.NetConn()
	}
	return context.WithValue(ctx, httpConnKey{}, conn.(*httpConn))
}

// Read lazily so the server's read deadline covers the prefix and a slow
// relay cannot hold up Accept. The prefix precedes even the TLS handshake.
func (c *httpConn) Read(p []byte) (int, error) {
	if c.proxy {
		ip, err := proxySource(c.Conn)
		if err != nil {
			return 0, err
		}
		if !c.claim(ip) {
			return 0, errLimit
		}
		c.proxy = false
	}
	return c.Conn.Read(p)
}

func proxySource(r io.Reader) (netip.Addr, error) {
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return netip.Addr{}, err
	}
	if string(header[:12]) != "\r\n\r\n\x00\r\nQUIT\n" || header[12] != 0x21 {
		return netip.Addr{}, errLogin
	}
	size := int(binary.BigEndian.Uint16(header[14:]))
	var n int
	switch header[13] {
	case 0x11:
		n = 4
	case 0x21:
		n = 16
	default:
		return netip.Addr{}, errLogin
	}
	if size < 2*n+4 || size > 1024 {
		return netip.Addr{}, errLogin
	}
	var data [1024]byte
	if _, err := io.ReadFull(r, data[:size]); err != nil {
		return netip.Addr{}, err
	}
	addr, _ := netip.AddrFromSlice(data[:n])
	if addr.IsMulticast() || addr.IsUnspecified() {
		return netip.Addr{}, errLogin
	}
	return addr.Unmap(), nil
}

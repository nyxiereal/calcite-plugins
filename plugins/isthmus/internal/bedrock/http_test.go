package bedrock

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestRelayBurst(t *testing.T) {
	l := testListener(t, 27210, func(c *Config) { c.Relays = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")} })
	for i := 1; i <= 20; i++ {
		if _, a := l.signal.reserve("127.0.0.1", uint64(i), "one"); a == nil {
			t.Fatalf("relay refused player %d", i)
		}
	}
	if _, a := l.signal.reserve("192.0.2.3", 2, "one"); a != nil {
		t.Fatal("duplicate account from another address")
	}
	for range 4 {
		if _, a := l.signal.reserve("192.0.2.3", 0, ""); a == nil {
			t.Fatal("direct address refused")
		}
	}
	if _, a := l.signal.reserve("192.0.2.3", 0, ""); a != nil {
		t.Fatal("untrusted peer bypassed per-IP limit")
	}
}

func TestIncompleteRequests(t *testing.T) {
	for _, limit := range []int{1, 20} {
		l := testListener(t, 27211, func(c *Config) { c.MaxPendingPerIP = limit })
		var first net.Conn
		for i := range max(16, limit) {
			c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if i == 0 {
				first = c
			}
			if _, err = io.WriteString(c, "POST /v1/join/42 HTTP/1.1\r\nHost: local\r\nContent-Length: 8192\r\nExpect: 100-continue\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			if line, err := bufio.NewReader(c).ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
				t.Fatal(line, err)
			}
		}
		if l.signal.lookup(1) != nil {
			t.Fatal("incomplete body reserved login slot")
		}
		post(t, l, offer(t), 200)
		_ = first.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := first.Read(make([]byte, 1)); err == nil || (err != io.EOF && err.(net.Error).Timeout()) {
			t.Fatal("oldest incomplete request was not evicted", err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProxyV2(t *testing.T) {
	const header = "\r\n\r\n\x00\r\nQUIT\n\x21\x11\x00\x0c\xc0\x00\x02\x4d\x7f\x00\x00\x01\x12\x34\x4a\xbc"
	body := offer(t)
	for i, relay := range []string{"127.0.0.1/32", "192.0.2.1/32"} {
		l := testListener(t, 27212+i, func(c *Config) { c.Relays = []netip.Prefix{netip.MustParsePrefix(relay)}; c.ProxyProtocol = true })
		c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err = fmt.Fprintf(c, "%sPOST /v1/join/42 HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", header, len(body), body); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err == nil {
			response.Body.Close()
		}
		l.signal.mu.Lock()
		var a *offerState
		for _, o := range l.signal.waiting {
			a = o
		}
		l.signal.mu.Unlock()
		if i == 0 {
			if err != nil || response.StatusCode != 200 || a == nil || a.ip.String() != "192.0.2.77" {
				t.Fatal("trusted relay lost address", err)
			}
		} else if a != nil || (err == nil && response.StatusCode == 200) {
			t.Fatal("accepted untrusted proxy")
		}
	}
	for _, bad := range []string{"", header[:21], strings.Replace(header, "\x21", "\x20", 1), strings.Replace(header, "\x11", "\x12", 1), strings.Replace(header, "\x00\x0c", "\xff\xff", 1)} {
		if _, err := proxySource(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted malformed header")
		}
	}
}

func TestRelayHTTPBudget(t *testing.T) {
	l := &httpListener{open: make(map[*httpConn]uint64)}
	relay := netip.MustParseAddr("10.0.0.1")
	direct := netip.MustParseAddr("192.0.2.1")
	newConn := func(ip netip.Addr) *httpConn {
		return &httpConn{ip: ip, relay: ip == relay, parent: l, opened: time.Now()}
	}
	for i := range 96 {
		c := newConn(relay)
		if l.admit(c) != nil {
			t.Fatal("relay exhausted too soon")
		}
		if i < 17 {
			addr := netip.MustParseAddr(fmt.Sprintf("2001:db8::%x", i+1))
			if c.claim(addr) != (i < 16) {
				t.Fatal("real IPv6 address budget ignored", i)
			}
		}
	}
	c := newConn(relay)
	if l.admit(c) != c {
		t.Fatal("relay displaced a new request")
	}
	if l.admit(newConn(direct)) != nil {
		t.Fatal("direct request denied")
	}
	if l.admit(newConn(netip.MustParseAddr("192.0.2.2"))) != nil {
		t.Fatal("direct capacity missing")
	}
}

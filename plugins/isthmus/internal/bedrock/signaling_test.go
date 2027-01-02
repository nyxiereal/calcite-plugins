package bedrock

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/df-mc/go-nethernet/endpoint"
	"github.com/pion/ice/v5"
	"github.com/pion/sdp/v3"
	"github.com/pion/stun/v5"
	"github.com/pion/webrtc/v5"
)

func offer(t *testing.T) string {
	t.Helper()
	id, err := nethernet.SelfSignedIdentity(testKey(t), "self")
	if err != nil {
		t.Fatal(err)
	}
	d := &nethernet.Description{
		ICE:        webrtc.ICEParameters{UsernameFragment: "testpeer", Password: "abcdefghijklmnopqrstuvwxyz"},
		DTLS:       webrtc.DTLSParameters{Fingerprints: []webrtc.DTLSFingerprint{{Algorithm: "sha-256", Value: strings.Repeat("AB:", 31) + "AB"}}},
		Candidates: []webrtc.ICECandidate{{Address: "127.0.0.1", Port: 27203, Protocol: webrtc.ICEProtocolUDP, Typ: webrtc.ICECandidateTypeHost, Component: 1, Foundation: "1", Priority: 2130706431}},
	}
	d.Identity, err = id.Sign(d)
	if err != nil {
		t.Fatal(err)
	}
	data, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func post(t *testing.T, l *Listener, body string, want int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+l.Addr().String()+"/v1/join/42", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("HTTP %d, want %d, %v", resp.StatusCode, want, err)
	}
	if want != 200 && len(b) != 0 {
		t.Fatal("error response included diagnostic details")
	}
	return string(b)
}

type failedWrite struct{ http.ResponseWriter }

func (w failedWrite) Write(data []byte) (int, error) {
	_, _ = w.ResponseWriter.Write(data)
	return 0, io.ErrClosedPipe
}

func TestLostAnswer(t *testing.T) {
	l := testListener(t, 27219, nil)
	body := offer(t)
	conn := &httpConn{ip: netip.MustParseAddr("127.0.0.1")}
	ctx := context.WithValue(t.Context(), httpConnKey{}, conn)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/join/42", strings.NewReader(body))
	w := httptest.NewRecorder()
	l.signal.ServeHTTP(failedWrite{w}, req)
	if retry := post(t, l, body, 200); retry == "" || retry != w.Body.String() {
		t.Fatal("retry after a lost answer changed ICE credentials or certificate")
	}
	post(t, l, strings.Replace(body, "testpeer", "changedpeer", 1), http.StatusTooManyRequests)
}

func TestOnlyPublicAddress(t *testing.T) {
	const public = "192.0.2.77"
	l := testListener(t, 27202, func(c *Config) { c.Advertised = []string{public}; c.MaxPendingPerIP = 1 })
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27203})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	post(t, l, "malformed SDP 127.0.0.1", 400)
	body := offer(t)
	response := post(t, l, body, 200)
	var d sdp.SessionDescription
	if err := d.UnmarshalString(response); err != nil {
		t.Fatal(err)
	}
	desc, err := nethernet.ParseDescription(&d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(response, "127.0.0.1") || d.Origin.UnicastAddress != public || d.MediaDescriptions[0].ConnectionInformation.Address.Address != public || len(desc.Candidates) != 1 {
		t.Fatal("non-public SDP address")
	}
	c := desc.Candidates[0]
	if c.Address != public || c.Port != 27202 || c.RelatedAddress != "" || c.Typ != webrtc.ICECandidateTypeHost {
		t.Fatal(c)
	}
	if _, ok := d.Attribute("ice-lite"); !ok {
		t.Fatal("missing ice-lite")
	}
	var buf [2048]byte
	_ = udp.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := udp.ReadFromUDP(buf[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("unsolicited ICE traffic", err)
	}
	request := stun.MustBuild(stun.BindingRequest, stun.TransactionID, stun.NewUsername(desc.ICE.UsernameFragment+":testpeer"), ice.AttrControlling(1), ice.PriorityAttr(2130706431), stun.NewShortTermIntegrity(desc.ICE.Password), stun.Fingerprint)
	if _, err := udp.WriteToUDP(request.Raw, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27202}); err != nil {
		t.Fatal(err)
	}
	_ = udp.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := udp.ReadFromUDP(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	reply := &stun.Message{Raw: buf[:n]}
	if err := reply.Decode(); err != nil || reply.Type != stun.BindingSuccess || reply.TransactionID != request.TransactionID {
		t.Fatal("bad STUN response", err)
	}
	var remote stun.XORMappedAddress
	if err := remote.GetFrom(reply); err != nil || remote.Port != 27203 || !remote.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatal("STUN must report only the client's endpoint", err)
	}
	for _, attr := range reply.Attributes {
		switch attr.Type {
		case stun.AttrXORMappedAddress, stun.AttrMessageIntegrity, stun.AttrFingerprint:
		default:
			t.Fatalf("unexpected STUN attribute %s", attr.Type)
		}
	}
}

func TestUnverifiedRequiresLoopback(t *testing.T) {
	for _, ip := range []string{"", "localhost", "0.0.0.0", "::", "192.0.2.12", "::ffff:127.0.0.1"} {
		if l, err := Listen(Config{Bind: ip, Port: 27204, Unverified: true}); err == nil {
			_ = l.Close()
			t.Errorf("accepted %q", ip)
		}
	}
	if cfg := (Config{Bind: "0.0.0.0", Port: 27204}); cfg.Unverified {
		t.Fatal("test mode enabled by default")
	} else if _, err := cfg.validate(); err == nil {
		t.Fatal("wildcard missing public IP")
	}
}

func TestHalfOpen(t *testing.T) {
	l := testListener(t, 27205, func(c *Config) { c.MaxPending = 2; c.MaxPendingPerIP = 1; c.LoginTimeout = 1500 * time.Millisecond })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := rawClient(t, ctx, l)
	defer c.Abort()
	// Model a blocked writer without relying on socket buffer timing.
	stalled := newPlayer(c)
	one := outgoing{data: []byte{1}}
	for range maxSendPackets {
		if err := stalled.enqueue(one); err != nil {
			t.Fatal(err)
		}
	}
	if err := stalled.enqueue(one); !errors.Is(err, errLimit) {
		t.Fatal("unbounded send queue", err)
	}
	large := newPlayer(c)
	if err := large.enqueue(outgoing{data: make([]byte, maxSendBytes)}); err != nil {
		t.Fatal(err)
	}
	if err := large.enqueue(one); !errors.Is(err, errLimit) {
		t.Fatal("unbounded queued bytes", err)
	}
	a := l.signal.lookup(1)
	if a == nil {
		t.Fatal("login not tracked through ICE")
	}
	if _, extra := l.signal.reserve("127.0.0.1", 0, ""); extra != nil {
		t.Fatal("per-IP limit ignored")
	}
	if _, other := l.signal.reserve("192.0.2.1", 0, ""); other == nil {
		t.Fatal("other address blocked")
	}
	if _, extra := l.signal.reserve("192.0.2.2", 0, ""); extra != nil {
		t.Fatal("global limit ignored")
	}
	select {
	case <-a.ctx.Done():
	case <-ctx.Done():
		t.Fatal("login deadline ignored")
	}
	select {
	case <-c.Context().Done():
	case <-ctx.Done():
		t.Fatal("half-open connection not closed")
	}
	if _, newAttempt := l.signal.reserve("127.0.0.1", 0, ""); newAttempt == nil {
		t.Fatal("deadline did not free slot")
	}
}

func TestTLSReload(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert"), filepath.Join(dir, "key")
	rotate := func(serial int64) {
		k := testKey(t)
		template := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, template, template, k.Public(), k)
		if err != nil {
			t.Fatal(err)
		}
		keyData, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		for path, block := range map[string]*pem.Block{cert: {Type: "CERTIFICATE", Bytes: der}, key: {Type: "EC PRIVATE KEY", Bytes: keyData}} {
			if err := os.WriteFile(path+".new", pem.EncodeToMemory(block), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		}
	}
	rotate(1)
	l := testListener(t, 27206, func(c *Config) { c.TLSCert = cert; c.TLSKey = key })
	check := func(want int64) {
		c, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if got := c.ConnectionState().PeerCertificates[0].SerialNumber.Int64(); got != want {
			t.Fatalf("got certificate %d, want %d", got, want)
		}
	}
	check(1)
	if err := os.WriteFile(key, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(1)
	rotate(2)
	check(2)
}

func rawClient(t *testing.T, ctx context.Context, l *Listener) *nethernet.Conn {
	t.Helper()
	d := clientNetwork(t).Dialer
	id, err := nethernet.SelfSignedIdentity(testKey(t), "self")
	if err != nil {
		t.Fatal(err)
	}
	d.Identity = id
	c, err := d.DialContext(ctx, "http://"+l.Addr().String(), endpoint.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSpawnTimeout(t *testing.T) {
	l := testListener(t, 27207, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c := rawClient(t, ctx, l)
	defer c.Abort()
	p := newPlayer(c)
	p.runtimeID = 1
	p.radius.Store(4)
	if err := p.spawn(50 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Context().Done():
	case <-ctx.Done():
		t.Fatal("missing spawn acknowledgement did not close the connection")
	}
	if err := p.Cause(); err == nil || !strings.Contains(err.Error(), "finish loading") {
		t.Fatal(err)
	}
}

func TestPersistentIdentity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "server.pem")
	start := func() string {
		l := testListener(t, 27209, func(c *Config) { c.IdentityFile = path })
		answer := post(t, l, offer(t), 200)
		var d sdp.SessionDescription
		if err := d.UnmarshalString(answer); err != nil {
			t.Fatal(err)
		}
		desc, err := nethernet.ParseDescription(&d)
		if err != nil {
			t.Fatal(err)
		}
		key, err := desc.Identity.PublicKey(true)
		if err != nil || desc.Identity.Verify(desc, key) != nil {
			t.Fatal("invalid server identity", err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := key.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if start() != start() {
		t.Fatal("server identity changed on restart")
	}
	for name, want := range map[string]os.FileMode{dir: 0700, path: 0600} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != want {
			t.Fatal("incorrect identity permissions", err)
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := serverKey(path); err == nil {
		t.Fatal("read exposed key")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := serverKey(path); err == nil {
		t.Fatal("silently replaced corrupt key")
	}
}

func TestHandshakeBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cfg := Config{MaxPending: 32, MaxPendingPerIP: 1, LoginTimeout: 15 * time.Second, Relays: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}
		s := &signaling{l: &Listener{ctx: ctx, cfg: cfg}, pending: make(map[uint64]*attempt)}
		const ip = "127.0.0.1"
		first, a := s.reserve(ip, 1, "first")
		if a == nil {
			t.Fatal("first attempt refused")
		}
		if _, dup := s.reserve(ip, 1, "first"); dup != nil {
			t.Fatal("duplicate fingerprint")
		}
		for _, fp := range []string{"second", "third"} {
			if _, retry := s.reserve(ip, 1, fp); retry == nil {
				t.Fatal("retry refused")
			}
		}
		if _, extra := s.reserve(ip, 1, "fourth"); extra != nil {
			t.Fatal("account cap ignored")
		}
		s.release(first)
		if s.lookup(first) != nil {
			t.Fatal("failed attempt still held")
		}
		id, _ := s.reserve(ip, 1, "first")
		for i := range 21 {
			if _, a := s.reserve(ip, uint64(i+2), "other"); a == nil {
				t.Fatal("unexpected refusal", i)
			}
		}
		if _, a := s.reserve(ip, 23, "other"); a != nil {
			t.Fatal("no separate handshake bound")
		}
		s.establish(id)
		if _, a := s.reserve(ip, 23, "other"); a == nil {
			t.Fatal("established attempt still charged")
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if len(s.pending) != 1 || s.lookup(id) == nil {
			t.Fatal("invalid handshake deadline")
		}
		if _, a := s.reserve("2001:db8::1", 30, "foo"); a == nil {
			t.Fatal("IPv6 denied")
		}
		if _, a := s.reserve("2001:db8::2", 31, "bar"); a != nil {
			t.Fatal("IPv6 /64 cap ignored")
		}
	})
}

func TestTrustPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		l := &Listener{ctx: ctx, cfg: Config{LoginTimeout: 15 * time.Second, MaxPending: 1, MaxPendingPerIP: 1}}
		s := &signaling{l: l, waiting: make(map[string]*offerState), pending: make(map[uint64]*attempt)}
		go s.expire()
		checkIdle := func(want int) {
			t.Helper()
			synctest.Wait()
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.waiting) != want || len(s.pending) != 0 {
				t.Fatalf("waiting=%d, want %d, active=%d", len(s.waiting), want, len(s.pending))
			}
		}
		add := func(id uint64, fp string) bool {
			o := &offerState{ip: netip.MustParseAddr("127.0.0.1"), xuid: id, fingerprint: fp, cert: &webrtc.Certificate{}, local: webrtc.ICEParameters{UsernameFragment: fp, Password: "secret"}, remote: webrtc.ICEParameters{UsernameFragment: "remote"}}
			return s.park(o) == o
		}
		if !add(1, "trust") || add(1, "trust") || !add(2, "silent") {
			t.Fatal("waiting offer admission")
		}
		time.Sleep(30 * time.Second)
		checkIdle(2)
		take := func(password string) *attempt {
			msg := stun.MustBuild(stun.BindingRequest, stun.TransactionID, stun.NewUsername("trust:remote"), stun.NewShortTermIntegrity(password), stun.Fingerprint)
			s.mu.Lock()
			defer s.mu.Unlock()
			_, a, _ := s.takeLocked("trust", "remote", msg)
			return a
		}
		if take("invalid") != nil {
			t.Fatal("invalid ICE started a handshake")
		}
		a := take("secret")
		if a == nil || time.Until(a.handshake) != 5*time.Second {
			t.Fatal("trust prompt consumed handshake time")
		}
		if deadline, ok := a.ctx.Deadline(); !ok || time.Until(deadline) != 15*time.Second {
			t.Fatal("trust prompt consumed login time")
		}
		if take("secret") != nil || add(1, "trust") {
			t.Fatal("accepted duplicate active offer")
		}
		time.Sleep(59 * time.Second)
		checkIdle(1)
		time.Sleep(2 * time.Second)
		checkIdle(0)
	})
}

func waitingOffer(ip string, id uint64, fp string) *offerState {
	return &offerState{ip: netip.MustParseAddr(ip), xuid: id, fingerprint: fp,
		local: webrtc.ICEParameters{UsernameFragment: fp}}
}

func TestWaitingOfferEviction(t *testing.T) {
	const victim = "192.0.2.1"
	const source = "192.0.2.2"
	s := &signaling{l: &Listener{ctx: t.Context()}, waiting: make(map[string]*offerState)}
	add := func(o *offerState) {
		t.Helper()
		if s.park(o) != o {
			t.Fatal("rejected", o.fingerprint)
		}
	}
	add(waitingOffer(victim, 1, "oldest"))
	for i := range 172 {
		add(waitingOffer(source, uint64(i+2), strconv.Itoa(i)))
	}
	if len(s.waiting) != 1+s.l.cfg.perIP() || s.waiting["oldest"] == nil {
		t.Fatal("one source displaced another player's trust prompt")
	}
	for i := len(s.waiting); i < maxWaiting; i++ {
		add(waitingOffer("2001:db8:"+strconv.Itoa(i)+"::1", uint64(200+i), "other"+strconv.Itoa(i)))
	}
	add(waitingOffer("192.0.2.3", 800, "fresh"))
	if len(s.waiting) != maxWaiting || s.waiting["oldest"] == nil || s.waiting[strconv.Itoa(172-s.l.cfg.perIP())] != nil {
		t.Fatal("did not evict the oldest offer in the largest group")
	}
}

func TestWaitingOfferGroups(t *testing.T) {
	for _, tc := range []struct {
		name         string
		relay, proxy bool
		want         int
	}{{"direct", false, false, 16}, {"relay", true, false, 24}, {"proxy", true, true, 16}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{ProxyProtocol: tc.proxy, MaxPending: 32, MaxPendingPerIP: 1, LoginTimeout: time.Minute}
			if tc.relay {
				cfg.Relays = []netip.Prefix{netip.MustParsePrefix("2001:db8::/64")}
			}
			s := &signaling{l: &Listener{ctx: t.Context(), cfg: cfg}, waiting: make(map[string]*offerState)}
			s.pending = make(map[uint64]*attempt)
			if _, a := s.reserve("2001:db8::1", 1, "first"); a == nil {
				t.Fatal("first handshake refused")
			}
			if _, a := s.reserve("2001:db8::1", 2, "second"); (a != nil) != (tc.relay && !tc.proxy) {
				t.Fatal("handshake exemption differs from waiting offer exemption")
			}
			for i := range 24 {
				ip := "2001:db8::" + strconv.Itoa(i+1)
				if tc.relay && !tc.proxy {
					ip = "2001:db8::1"
				}
				if s.park(waitingOffer(ip, uint64(i+1), strconv.Itoa(i))) == nil {
					t.Fatal("rejected", i)
				}
			}
			if len(s.waiting) != tc.want {
				t.Fatalf("got %d offers, want %d", len(s.waiting), tc.want)
			}
		})
	}
}

func TestWaitingOfferReplays(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		age          time.Duration
	}{{"same address with older tokens", "192.0.2.1", time.Minute}, {"different address with same token", "192.0.2.2", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			s := &signaling{l: &Listener{ctx: t.Context()}, waiting: make(map[string]*offerState)}
			now := time.Now()
			o := waitingOffer("192.0.2.1", 1, "genuine")
			o.issued = now
			s.park(o)
			expires := o.expires
			if s.park(waitingOffer("192.0.2.2", 1, "genuine")) != nil {
				t.Fatal("returned answer to another source")
			}
			if s.park(waitingOffer("192.0.2.1", 1, "genuine")) != o || !expires.Equal(o.expires) {
				t.Fatal("retry replaced or extended original offer")
			}
			for i := range 3 {
				replay := waitingOffer(tc.source, 1, strconv.Itoa(i))
				replay.issued = now.Add(-tc.age)
				s.park(replay)
			}
			if len(s.waiting) != 3 || s.waiting["genuine"] != o {
				t.Fatal("replays displaced genuine offer")
			}
		})
	}
}

// Package bedrock accepts Bedrock clients over HTTP-signalled NetherNet.
package bedrock

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/pion/ice/v5"
)

type Config struct {
	// Bind is a literal IP. TCP and UDP share Port.
	Bind string
	Port int
	// IdentityFile keeps the server key across restarts. Empty selects a temporary key.
	IdentityFile string
	// Relays share the global limit. ProxyProtocol requires a PROXY v2 TCP header from them.
	Relays        []netip.Prefix
	ProxyProtocol bool
	// Advertised lists literal public IPs of the same family. Required for wildcard binds.
	Advertised                  []string
	TLSCert, TLSKey             string
	Unverified                  bool
	Status                      func() Status
	MaxPending, MaxPendingPerIP int
	LoginTimeout                time.Duration
}

type Status struct {
	MOTD, Level         string
	Players, MaxPlayers int
}

type Listener struct {
	cfg       Config
	ctx       context.Context
	cancel    context.CancelFunc
	auth      authenticator
	server    *http.Server
	tcp       net.Listener
	mux       ice.UDPMux
	key       *ecdsa.PrivateKey
	signal    *signaling
	ready     chan *Player
	workers   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

func (cfg *Config) validate() (netip.AddrPort, error) {
	ip, err := netip.ParseAddr(cfg.Bind)
	addr := netip.AddrPortFrom(ip, uint16(cfg.Port))
	if err != nil || ip.Zone() != "" || ip.Is4In6() || cfg.Port < 1 || cfg.Port > 65535 || ip.IsMulticast() {
		return addr, errors.New("bind must be a literal IP and port")
	}
	if cfg.Unverified && !addr.Addr().IsLoopback() {
		return addr, errors.New("unverified Bedrock logins require a loopback bind")
	}
	if len(cfg.Advertised) == 0 {
		cfg.Advertised = []string{addr.Addr().String()}
	}
	for i, s := range cfg.Advertised {
		ip, err := netip.ParseAddr(s)
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsUnspecified() || ip.IsMulticast() || ip.BitLen() != addr.Addr().BitLen() {
			return addr, errors.New("advertise explicit IPs matching the bind family")
		}
		cfg.Advertised[i] = ip.String()
	}
	if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
		return addr, errors.New("both TLS certificate and key are required")
	}
	if cfg.ProxyProtocol && len(cfg.Relays) == 0 {
		return addr, errors.New("PROXY protocol requires trusted relays")
	}
	for _, prefix := range cfg.Relays {
		if !prefix.IsValid() || prefix.Addr().Is4In6() || prefix.Addr().BitLen() != addr.Addr().BitLen() || prefix.Bits() == 0 {
			return addr, errors.New("invalid trusted relay prefix")
		}
	}
	if cfg.MaxPending == 0 {
		cfg.MaxPending = 32
	}
	if cfg.MaxPendingPerIP == 0 {
		cfg.MaxPendingPerIP = 4
	}
	if cfg.LoginTimeout == 0 {
		cfg.LoginTimeout = 15 * time.Second
	}
	if cfg.MaxPending < 1 || cfg.MaxPending > 64 || cfg.MaxPendingPerIP < 1 || cfg.LoginTimeout < 0 {
		return addr, errors.New("invalid login limits")
	}
	return addr, nil
}

func Listen(cfg Config) (*Listener, error) {
	cfg.Relays = append([]netip.Prefix(nil), cfg.Relays...)
	cfg.Advertised = append([]string(nil), cfg.Advertised...)
	addr, err := cfg.validate()
	if err != nil {
		return nil, err
	}
	var key *ecdsa.PrivateKey
	if cfg.IdentityFile != "" {
		key, err = serverKey(cfg.IdentityFile)
	} else {
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	}
	if err != nil {
		return nil, err
	}
	var tlsConfig *tls.Config
	if cfg.TLSCert != "" {
		tlsConfig, err = reloadTLS(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return nil, err
		}
	}
	l := &Listener{key: key, cfg: cfg, ready: make(chan *Player)}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	l.auth.test = cfg.Unverified
	network := "4"
	if addr.Addr().Is6() {
		network = "6"
	}
	tcp, err := net.Listen("tcp"+network, addr.String())
	if err != nil {
		l.cancel()
		return nil, err
	}
	l.tcp = &httpListener{Listener: tcp, cfg: cfg, open: make(map[*httpConn]uint64)}
	udp, err := net.ListenUDP("udp"+network, net.UDPAddrFromAddrPort(addr))
	if err != nil {
		l.cancel()
		_ = l.tcp.Close()
		return nil, err
	}
	public := &net.UDPAddr{IP: net.ParseIP(cfg.Advertised[0]), Port: cfg.Port}
	l.signal = &signaling{l: l, pending: make(map[uint64]*attempt), waiting: make(map[string]*offerState)}
	l.mux = ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: publicSocket{udp, public, l.signal}})
	l.server = &http.Server{
		Handler: l.signal, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: cfg.LoginTimeout + 5*time.Second,
		MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0), ConnContext: connectionContext,
	}
	l.server.SetKeepAlivesEnabled(false)
	if tlsConfig != nil {
		l.tcp = tls.NewListener(l.tcp, tlsConfig)
	}
	if !cfg.Unverified {
		l.workers.Go(func() { l.auth.maintain(l.ctx, discoverKeys) })
	}
	l.workers.Go(l.signal.expire)
	go func() {
		if err := l.server.Serve(l.tcp); !errors.Is(err, http.ErrServerClosed) {
			_ = l.Close()
		}
	}()
	return l, nil
}

func (l *Listener) Addr() net.Addr { return l.tcp.Addr() }

func (l *Listener) Accept() (*Player, error) {
	for {
		select {
		case <-l.ctx.Done():
			return nil, net.ErrClosed
		case p := <-l.ready:
			if p.Context().Err() == nil {
				return p, nil
			}
		}
	}
}

func (l *Listener) login(c *peer, id uint64, a *attempt) {
	stop := context.AfterFunc(a.ctx, func() { _ = c.Abort() })
	player := newPlayer(c)
	if err := player.login(a.ctx, &l.auth, a.ip); err != nil || a.xuid != 0 && player.Identity.XUID != a.xuid || !stop() {
		return
	}
	shutdown := context.AfterFunc(l.ctx, func() { _ = player.Disconnect("Server closed") })
	defer shutdown()
	l.workers.Go(player.writeLoop)
	select {
	case <-l.ctx.Done():
	case <-a.ctx.Done():
	case <-c.Context().Done():
	case l.ready <- player:
		l.signal.release(id)
		<-c.Context().Done()
	}
}

func (l *Listener) Close() error {
	l.closeOnce.Do(func() {
		l.cancel()
		l.closeErr = l.server.Close()
		l.signal.mu.Lock()
		clear(l.signal.waiting)
		l.signal.mu.Unlock()
		l.workers.Wait()
		l.closeErr = errors.Join(l.closeErr, l.mux.Close())
	})
	return l.closeErr
}

// Check both paths at each handshake. Keep the last working pair through a partial rotation.
func reloadTLS(cert, key string) (*tls.Config, error) {
	var mu sync.Mutex
	var current *tls.Certificate
	var prev [2]os.FileInfo
	load := func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		var files [2]os.FileInfo
		changed := false
		for i, name := range []string{cert, key} {
			f, err := os.Stat(name)
			if err != nil {
				if current != nil {
					return current, nil
				}
				return nil, err
			}
			files[i] = f
			old := prev[i]
			if old == nil || !os.SameFile(old, f) || !f.ModTime().Equal(old.ModTime()) || f.Size() != old.Size() {
				changed = true
			}
		}
		if changed {
			pair, err := tls.LoadX509KeyPair(cert, key)
			if err == nil {
				current = &pair
				prev = files
			} else if current == nil {
				return nil, err
			}
		}
		return current, nil
	}
	if _, err := load(nil); err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: load}, nil
}

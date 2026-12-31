package bedrock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/df-mc/go-nethernet/endpoint"
	"github.com/pion/sdp/v3"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const frameSize = 16 << 10
const handshakeTimeout = 5 * time.Second

// Give the mux one public address, even on a wildcard socket. ICE-lite learns
// the peer from authenticated inbound checks, so it needs no STUN server.
type publicSocket struct {
	net.PacketConn
	addr   net.Addr
	signal *signaling
}

func (s publicSocket) LocalAddr() net.Addr { return s.addr }

type attempt struct {
	ip          string
	xuid        uint64
	ctx         context.Context
	handshake   time.Time
	fingerprint string
	timer       *time.Timer
	established bool
	cancel      context.CancelFunc
}

type signaling struct {
	waiting map[string]*offerState
	l       *Listener
	mu      sync.Mutex
	next    uint64
	pending map[uint64]*attempt
}

func (s *signaling) reserve(ip string, xuid uint64, fingerprint string) (uint64, *attempt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserveLocked(ip, xuid, fingerprint)
}

func (s *signaling) reserveLocked(ip string, xuid uint64, fingerprint string) (uint64, *attempt) {
	if len(s.pending) >= s.l.cfg.MaxPending || s.l.ctx.Err() != nil {
		return 0, nil
	}
	addr := netip.MustParseAddr(ip)
	group := addressGroup(addr)
	var count, account, handshakes int
	for _, a := range s.pending {
		if !a.established {
			handshakes++
		}
		if a.xuid == xuid {
			if fingerprint != "" && a.fingerprint == fingerprint {
				return 0, nil
			}
			account++
		}
		if addressGroup(netip.MustParseAddr(a.ip)) == group {
			count++
		}
	}
	if handshakes >= 24 || (xuid != 0 && account >= 3) || (count >= s.l.cfg.MaxPendingPerIP && !s.l.cfg.sharedRelay(addr)) {
		return 0, nil
	}
	s.next++
	id := s.next
	ctx, cancel := context.WithTimeout(s.l.ctx, s.l.cfg.LoginTimeout)
	handshake := min(handshakeTimeout, s.l.cfg.LoginTimeout)
	a := &attempt{ip: ip, xuid: xuid, fingerprint: fingerprint, ctx: ctx, cancel: cancel, handshake: time.Now().Add(handshake)}
	s.pending[id] = a
	a.timer = time.AfterFunc(handshake, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !a.established {
			a.cancel()
			delete(s.pending, id)
		}
	})
	context.AfterFunc(ctx, func() { s.release(id) })
	return id, a
}

func (s *signaling) establish(id uint64) *attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pending[id]
	if a != nil {
		a.established = true
		a.timer.Stop()
	}
	return a
}

func (s *signaling) lookup(id uint64) *attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending[id]
}

func (s *signaling) release(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.pending[id]; a != nil {
		delete(s.pending, id)
		a.timer.Stop()
		a.cancel()
	}
}

func (s *signaling) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" && r.URL.Path == "/v1/join" {
		var status Status
		if s.l.cfg.Status != nil {
			status = s.l.cfg.Status()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(endpoint.Status{
			ServerName: status.MOTD, LevelName: status.Level,
			PlayerCount: status.Players, MaxPlayerCount: status.MaxPlayers,
			Protocol: protocol.CurrentProtocol, Version: protocol.CurrentVersion,
		})
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/v1/join/")
	if _, err := strconv.ParseUint(name, 10, 64); !ok || err != nil || r.Method != "POST" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var offer sdp.SessionDescription
	if err := offer.Unmarshal(data); err != nil || len(offer.MediaDescriptions) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	media := offer.MediaDescriptions[0]
	size, _ := media.Attribute("max-message-size")
	maxSize, err := strconv.ParseUint(size, 10, 32)
	if err != nil || maxSize < 1024 || maxSize > 262144 || len(offer.Attributes)+len(media.Attributes) > 128 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	conn := r.Context().Value(httpConnKey{}).(*httpConn)
	desc, err := nethernet.ParseDescription(&offer)
	if err != nil || desc.Identity == nil || len(desc.DTLS.Fingerprints) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fingerprint := strings.ToUpper(desc.DTLS.Fingerprints[0].Value)
	if len(fingerprint) == 0 || len(fingerprint) > 256 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	state, err := s.l.auth.verifyOffer(r.Context(), desc.Identity)
	if err != nil || desc.Identity.Verify(desc, state.key) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if len(desc.ICE.UsernameFragment) > 256 || len(desc.ICE.Password) > 256 || len(desc.DTLS.Fingerprints[0].Algorithm) > 12 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Clone short fields so a waiting offer cannot pin the full SDP.
	desc.ICE.UsernameFragment = strings.Clone(desc.ICE.UsernameFragment)
	desc.ICE.Password = strings.Clone(desc.ICE.Password)
	desc.DTLS.Fingerprints[0].Algorithm = strings.Clone(desc.DTLS.Fingerprints[0].Algorithm)
	fingerprint = strings.Clone(fingerprint)
	desc.DTLS.Fingerprints[0].Value = fingerprint
	conn.active.Store(true)
	state.ip = conn.ip
	if conn.source.IsValid() {
		state.ip = conn.source
	}
	state.digest = sha256.Sum256(data)
	state.fingerprint = fingerprint
	state.remote, state.dtls, state.sctp = desc.ICE, desc.DTLS, desc.SCTP
	state.local.UsernameFragment, state.local.Password = rand.Text()[:16], rand.Text()
	state = s.park(state)
	if state == nil {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	answer, err := state.answer()
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/sdp")
	// The client can retry the same offer if this write fails.
	_, _ = io.WriteString(w, answer)
}

// go-nethernet writes a loopback origin even behind NAT. Replace it and
// announce only the configured aliases of this one UDP socket.
func (s *signaling) publicAnswer(data string) (string, error) {
	var d sdp.SessionDescription
	if err := d.UnmarshalString(data); err != nil {
		return "", err
	}
	addresses := s.l.cfg.Advertised
	addr := s.l.tcp.Addr().(*net.TCPAddr).AddrPort()
	family := "IP4"
	if addr.Addr().Is6() {
		family = "IP6"
	}
	d.Origin.UnicastAddress = addresses[0]
	d.Origin.AddressType = family
	d.WithPropertyAttribute("ice-lite")
	m := d.MediaDescriptions[0]
	m.ConnectionInformation = &sdp.ConnectionInformation{NetworkType: "IN", AddressType: family, Address: &sdp.Address{Address: addresses[0]}}
	m.MediaName.Port = sdp.RangedPort{Value: int(addr.Port())}
	attrs := m.Attributes
	m.Attributes = nil
	for i, ip := range addresses {
		m.WithValueAttribute("candidate", fmt.Sprintf("%d 1 udp %d %s %d typ host generation 0", i+1, 2130706431-i, ip, addr.Port()))
	}
	for _, attr := range attrs {
		if attr.Key == "max-message-size" {
			attr.Value = strconv.Itoa(frameSize)
		}
		if !attr.IsICECandidate() {
			m.Attributes = append(m.Attributes, attr)
		}
	}
	b, err := d.Marshal()
	return string(b), err
}

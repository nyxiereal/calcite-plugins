package bedrock

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/pion/stun/v5"
	"github.com/pion/webrtc/v5"
)

const (
	trustTimeout = 90 * time.Second
	maxWaiting   = 512
)

// The trust prompt appears after SDP but before ICE. Don't allocate an ICE
// agent, mux connection or goroutine until the client authenticates a check.
type offerState struct {
	ip            netip.Addr
	fingerprint   string
	digest        [32]byte
	answer        func() (string, error)
	issued        time.Time
	xuid          uint64
	key           *ecdsa.PublicKey
	cert          *webrtc.Certificate
	local, remote webrtc.ICEParameters
	dtls          webrtc.DTLSParameters
	sctp          webrtc.SCTPCapabilities
	expires       time.Time
}

func (s *signaling) answer(o *offerState) (string, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	cert, err := webrtc.GenerateCertificate(private)
	if err != nil {
		return "", err
	}
	fingerprints, err := cert.GetFingerprints()
	if err != nil {
		return "", err
	}
	for i := range fingerprints {
		fingerprints[i].Value = strings.ToUpper(fingerprints[i].Value)
	}
	role := webrtc.DTLSRoleClient
	if o.dtls.Role == webrtc.DTLSRoleClient {
		role = webrtc.DTLSRoleServer
	}
	answer := &nethernet.Description{ICE: o.local, DTLS: webrtc.DTLSParameters{Fingerprints: fingerprints, Role: role}}
	identity, err := nethernet.ServerIdentity(s.l.key, "self")
	if err != nil {
		return "", err
	}
	answer.Identity, err = identity.Sign(answer)
	if err != nil {
		return "", err
	}
	b, err := answer.Encode()
	if err != nil {
		return "", err
	}
	data, err := s.publicAnswer(string(b))
	if err == nil {
		s.mu.Lock()
		o.cert = cert
		s.mu.Unlock()
	}
	return data, err
}

func (s *signaling) park(o *offerState) *offerState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l.ctx.Err() != nil {
		return nil
	}
	for _, a := range s.pending {
		if a.xuid == o.xuid && a.fingerprint == o.fingerprint {
			return nil
		}
	}
	now := time.Now()
	group := addressGroup(o.ip)
	var own, local *offerState
	var accountCount, localCount int
	for id, other := range s.waiting {
		if !now.Before(other.expires) {
			delete(s.waiting, id)
			continue
		}
		sameGroup := addressGroup(other.ip) == group
		if sameGroup {
			localCount++
			if local == nil || other.expires.Before(local.expires) {
				local = other
			}
		}
		if other.xuid != o.xuid {
			continue
		}
		if other.fingerprint == o.fingerprint {
			if other.ip == o.ip && other.digest == o.digest {
				return other
			}
			return nil
		}
		if o.xuid != 0 {
			accountCount++
			if own == nil || other.replaceBefore(own, group) {
				own = other
			}
		}
	}
	cfg := s.l.cfg
	full := localCount >= cfg.perIP() && !cfg.sharedRelay(o.ip)
	switch {
	case accountCount >= 3:
		if o.issued.Before(own.issued) || full && addressGroup(own.ip) != group {
			return nil
		}
		delete(s.waiting, own.local.UsernameFragment)
	case full:
		delete(s.waiting, local.local.UsernameFragment)
	case len(s.waiting) >= maxWaiting:
		delete(s.waiting, s.largestGroupVictim())
	}
	o.expires = now.Add(trustTimeout)
	o.answer = sync.OnceValues(func() (string, error) {
		answer, err := s.answer(o)
		if err != nil {
			s.mu.Lock()
			delete(s.waiting, o.local.UsernameFragment)
			s.mu.Unlock()
		}
		return answer, err
	})
	s.waiting[o.local.UsernameFragment] = o
	return o
}

// Replays arrive later with older signed timestamps. For a shared token,
// replace the sender's own offer before taking another group's slot.
func (o *offerState) replaceBefore(other *offerState, group netip.Addr) bool {
	if !o.issued.Equal(other.issued) {
		return o.issued.Before(other.issued)
	}
	local := addressGroup(o.ip) == group
	if local != (addressGroup(other.ip) == group) {
		return local
	}
	return o.expires.Before(other.expires)
}

func (s *signaling) largestGroupVictim() string {
	counts := make(map[netip.Addr]int)
	for _, o := range s.waiting {
		counts[addressGroup(o.ip)]++
	}
	var oldest *offerState
	var largest int
	for _, o := range s.waiting {
		n := counts[addressGroup(o.ip)]
		if oldest == nil || n > largest || n == largest && o.expires.Before(oldest.expires) {
			largest, oldest = n, o
		}
	}
	return oldest.local.UsernameFragment
}

func (s *signaling) expire() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.l.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			expired := 0
			for id, o := range s.waiting {
				if !now.Before(o.expires) {
					delete(s.waiting, id)
					expired++
				}
			}
			s.mu.Unlock()
			if expired > 0 {
				slog.Debug("NetherNet offers expired before ICE", "count", expired)
			}
		}
	}
}

func (c publicSocket) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(b)
	if err == nil && stun.IsMessage(b[:n]) {
		c.signal.activate(b[:n], c.addr)
	}
	return n, addr, err
}

func (s *signaling) activate(b []byte, local net.Addr) {
	msg := stun.Message{Raw: b}
	if msg.Decode() != nil || msg.Type != stun.BindingRequest {
		return
	}
	user, err := msg.Get(stun.AttrUsername)
	if err != nil {
		return
	}
	fragment, remote, ok := strings.Cut(string(user), ":")
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, a, o := s.takeLocked(fragment, remote, &msg)
	if a == nil {
		return
	}
	// Register the ICE fragment before the mux routes the first datagram.
	conn, err := s.l.mux.GetConn(fragment, local)
	if err != nil {
		a.cancel()
		return
	}
	s.l.workers.Go(func() {
		defer conn.Close()
		defer s.release(id)
		s.l.connect(id, a, o)
	})
}

func (s *signaling) takeLocked(fragment, remote string, msg *stun.Message) (uint64, *attempt, *offerState) {
	o := s.waiting[fragment]
	if o == nil || o.cert == nil || remote != o.remote.UsernameFragment || !time.Now().Before(o.expires) {
		return 0, nil, nil
	}
	mac, err := msg.Get(stun.AttrMessageIntegrity)
	if err != nil || len(mac) != 20 || stun.NewShortTermIntegrity(o.local.Password).Check(msg) != nil {
		return 0, nil, nil
	}
	id, a := s.reserveLocked(o.ip.String(), o.xuid, o.fingerprint)
	if a == nil {
		return 0, nil, nil
	}
	delete(s.waiting, fragment)
	return id, a, o
}

package bedrock

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"log/slog"
	"net"
	"strings"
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
	ip, fingerprint string
	xuid            uint64
	key             *ecdsa.PublicKey
	cert            *webrtc.Certificate
	local, remote   webrtc.ICEParameters
	dtls            webrtc.DTLSParameters
	sctp            webrtc.SCTPCapabilities
	expires         time.Time
}

func (s *signaling) answer(o *offerState) (string, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	o.cert, err = webrtc.GenerateCertificate(private)
	if err != nil {
		return "", err
	}
	fingerprints, err := o.cert.GetFingerprints()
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
	o.local = webrtc.ICEParameters{UsernameFragment: rand.Text()[:16], Password: rand.Text()}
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
	return s.publicAnswer(string(b))
}

func (s *signaling) park(o *offerState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l.ctx.Err() != nil {
		return false
	}
	var oldest, own *offerState
	count := 0
	for _, a := range s.pending {
		if a.xuid == o.xuid && a.fingerprint == o.fingerprint {
			return false
		}
	}
	for _, other := range s.waiting {
		if oldest == nil || other.expires.Before(oldest.expires) {
			oldest = other
		}
		if other.xuid == o.xuid {
			if other.fingerprint == o.fingerprint {
				return false
			}
			if o.xuid != 0 {
				count++
				if own == nil || other.expires.Before(own.expires) {
					own = other
				}
			}
		}
	}
	if count >= 3 || len(s.waiting) >= maxWaiting {
		if own != nil {
			oldest = own
		}
		delete(s.waiting, oldest.local.UsernameFragment)
	}
	o.expires = time.Now().Add(trustTimeout)
	s.waiting[o.local.UsernameFragment] = o
	return true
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
	if o == nil || remote != o.remote.UsernameFragment || !time.Now().Before(o.expires) {
		return 0, nil, nil
	}
	mac, err := msg.Get(stun.AttrMessageIntegrity)
	if err != nil || len(mac) != 20 || stun.NewShortTermIntegrity(o.local.Password).Check(msg) != nil {
		return 0, nil, nil
	}
	id, a := s.reserveLocked(o.ip, o.xuid, o.fingerprint)
	if a == nil {
		return 0, nil, nil
	}
	delete(s.waiting, fragment)
	return id, a, o
}

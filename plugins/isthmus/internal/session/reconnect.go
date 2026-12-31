package session

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

type backend struct {
	events         <-chan java.Event
	cookies        map[string][]byte
	retryAt, until time.Time
	backoff        time.Duration
	playing        bool
}

func (s *session) dial() error {
	ctx, stop := context.WithTimeout(s.ctx, 5*time.Second)
	defer stop()
	j, err := java.Dial(ctx, java.Options{ForwardPing: true, ManualChunkAck: true, Identity: s.bed.Identity, Address: s.config.JavaAddress, Secret: s.config.VelocitySecret, ViewDistance: s.config.ViewDistance, Locale: s.locale, Render: s.language.Plain, Cookies: s.backend.cookies})
	if err == nil {
		s.java = j
		s.backend.events = j.Events()
	}
	return err
}

// Only the configured local endpoint can receive forwarded logins and cookies.
func sameServer(address string, t java.Transfer) bool {
	host, port, err := net.SplitHostPort(address)
	return err == nil && port == strconv.Itoa(int(t.Port)) && (host == t.Host || net.ParseIP(host) != nil && net.ParseIP(host).Equal(net.ParseIP(t.Host)))
}

func (s *session) retry(reason string) {
	b := &s.backend
	if b.events != nil {
		_ = s.java.Close()
		b.events = nil
		if b.playing || s.started {
			s.handle(java.Reconfiguring{})
		}
	}
	if reason != "" {
		s.reason = reason
	}
	now := time.Now()
	if b.until.IsZero() {
		b.until = now.Add(time.Minute)
	}
	b.backoff = min(4*time.Second, max(250*time.Millisecond, b.backoff*2))
	b.retryAt = now.Add(b.backoff)
}

func (s *session) connectTick(now time.Time) bool {
	b := &s.backend
	if !b.until.IsZero() && now.After(b.until) {
		if s.reason == "" {
			s.reason = "Calcite did not come back online"
		}
		return false
	}
	if b.events == nil && !now.Before(b.retryAt) {
		if err := s.dial(); err != nil {
			s.retry("")
		}
	}
	return true
}

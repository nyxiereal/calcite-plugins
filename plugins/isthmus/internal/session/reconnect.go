package session

import (
	"context"
	"errors"
	"io"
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
			s.connectionFailed(err)
		}
	}
	return true
}

// Calcite localizes restart_rejoin and update_rejoin before sending them.
// Custom refusal messages go straight to the player.
func restarting(reason string) bool {
	switch reason {
	case "The server is restarting. Join again in a moment.",
		"服务端正在重启，请稍后重新加入。",
		"サーバーを再起動しています。しばらくしてから再接続してください。",
		"El servidor se está reiniciando. Vuelve a entrar en un momento.",
		"O servidor está reiniciando. Entre de novo daqui a pouco.",
		"Serveren starter på nytt. Koble til igjen om et øyeblikk.",
		"Servern startar om. Anslut igen om en stund.",
		"Der Server startet neu. Tritt gleich wieder bei.",
		"Serwer uruchamia się ponownie. Dołącz za chwilę.",
		"The server updated. Join again in a moment.",
		"服务端已更新，请稍后重新加入。",
		"サーバーを更新しました。しばらくしてから再接続してください。",
		"El servidor se ha actualizado. Vuelve a entrar en un momento.",
		"O servidor foi atualizado. Entre de novo daqui a pouco.",
		"Serveren er oppdatert. Koble til igjen om et øyeblikk.",
		"Servern är uppdaterad. Anslut igen om en stund.",
		"Der Server wurde aktualisiert. Tritt gleich wieder bei.",
		"Serwer został zaktualizowany. Dołącz za chwilę.":
		return true
	}
	return false
}

func (s *session) connectionFailed(err error) {
	var op *net.OpError
	if err == nil || errors.As(err, &op) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		s.retry("")
		return
	}
	s.reason = "Cannot connect to Calcite"
	s.err = err
}

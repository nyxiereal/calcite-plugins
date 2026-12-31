package session

import (
	"errors"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"io"
	"net"
	"testing"
)

func TestLoginRefusal(t *testing.T) {
	for _, phase := range []string{"login", "configuration", "play"} {
		for _, reason := range []string{"You are banned", "You're not whitelisted", "Restarting is forbidden", "The server is restarting. Join again in a moment.", "Serwer został zaktualizowany. Dołącz za chwilę."} {
			s := session{}
			s.handle(java.Disconnect{Phase: phase, Reason: reason})
			retry := phase != "play" && (reason == "The server is restarting. Join again in a moment." || reason == "Serwer został zaktualizowany. Dołącz za chwilę.")
			if s.reason != reason || (s.err == nil) != retry || !s.backend.retryAt.IsZero() != retry {
				t.Fatal(phase, reason, s.err, s.backend.retryAt)
			}
		}
	}
}

func TestConnectionFailure(t *testing.T) {
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, &net.OpError{Op: "dial", Err: errors.New("connection refused")}} {
		s := session{}
		s.connectionFailed(err)
		if s.backend.retryAt.IsZero() || s.err != nil {
			t.Fatal(err)
		}
	}
	s := session{}
	s.connectionFailed(errors.New("invalid Java connection options"))
	if !s.backend.retryAt.IsZero() || s.err == nil {
		t.Fatal("retried malformed login")
	}
}

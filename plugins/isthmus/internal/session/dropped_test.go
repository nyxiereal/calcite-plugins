package session

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDropped(t *testing.T) {
	if got := dropped(nil, "the client said goodbye", true, time.Hour); got != "Bedrock client left after 1h0m0s: the client said goodbye" {
		t.Fatal(got)
	}
	if got := dropped(nil, "x", false, 3940*time.Millisecond); !strings.Contains(got, "while joining, after 3.9s: x") {
		t.Fatal(got)
	}
	if got := dropped(errors.New("malformed Bedrock packet"), "x", true, time.Second); !strings.HasSuffix(got, "after 1s: malformed Bedrock packet") {
		t.Fatal(got)
	}
}

package session

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDropped(t *testing.T) {
	if got := dropped(nil, true, time.Hour); got != "" {
		t.Fatal(got)
	}
	if got := dropped(nil, false, 3940*time.Millisecond); !strings.Contains(got, "while joining, after 3.9s") {
		t.Fatal(got)
	}
	if got := dropped(errors.New("malformed Bedrock packet"), true, time.Second); !strings.HasSuffix(got, "after 1s: malformed Bedrock packet") {
		t.Fatal(got)
	}
}

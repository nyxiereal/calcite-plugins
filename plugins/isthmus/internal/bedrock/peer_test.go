package bedrock

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/ice/v5"
	"github.com/pion/stun/v5"
	"github.com/pion/webrtc/v5"
)

func TestICERebind(t *testing.T) {
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: socket})
	defer mux.Close()
	agent, err := ice.NewAgent(ice.WithICELite(true), ice.WithIncludeLoopback(), ice.WithUDPMux(mux), ice.WithBindingRequestHandler(new(icePath).check))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	gathered := make(chan struct{})
	if err := agent.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(gathered)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.Gather(ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeHost}), ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4})); err != nil {
		t.Fatal(err)
	}
	<-gathered
	ufrag, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := agent.StartAccept("testpeer", "abcdefghijklmnopqrstuvwxyz")
	if err != nil {
		t.Fatal(err)
	}
	dial := func() *net.UDPConn {
		c, err := net.DialUDP("udp4", nil, socket.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	old, next := dial(), dial()
	check := func(c *net.UDPConn, user, password string, valid bool, nomination ...stun.Setter) {
		t.Helper()
		attrs := []stun.Setter{stun.BindingRequest, stun.TransactionID, stun.NewUsername(ufrag + ":" + user), ice.AttrControlling(1), ice.PriorityAttr(2130706431)}
		attrs = append(attrs, nomination...)
		msg := stun.MustBuild(append(attrs, stun.NewShortTermIntegrity(password), stun.Fingerprint)...)
		if _, err := c.Write(msg.Raw); err != nil {
			t.Fatal(err)
		}
		timeout := time.Second
		if !valid {
			timeout = 100 * time.Millisecond
		}
		_ = c.SetReadDeadline(time.Now().Add(timeout))
		var b [2048]byte
		n, err := c.Read(b[:])
		if !valid {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("invalid check received a reply: %v", err)
			}
			return
		}
		reply := stun.Message{Raw: b[:n]}
		if err != nil || reply.Decode() != nil || reply.Type != stun.BindingSuccess || reply.TransactionID != msg.TransactionID {
			t.Fatal("missing STUN response", err)
		}
	}
	selected := func(want *net.UDPConn) {
		t.Helper()
		// Pion answers a check before it selects the pair.
		for end := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
			pair, err := agent.GetSelectedCandidatePair()
			if err == nil && pair != nil && pair.Remote.Port() == want.LocalAddr().(*net.UDPAddr).Port {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("selected %v, want %v: %v", pair, want.LocalAddr(), err)
			}
		}
	}
	check(old, "testpeer", pwd, true)
	if pair, err := agent.GetSelectedCandidatePair(); err != nil || pair != nil {
		t.Fatalf("selected before nomination: %v, %v", pair, err)
	}
	check(old, "testpeer", pwd, true, ice.UseCandidate())
	check(next, "testpeer", pwd, true)
	selected(old)
	time.Sleep(260 * time.Millisecond)
	check(next, "testpeer", "wrong", false)
	check(next, "other", pwd, false)
	selected(old)
	check(next, "testpeer", pwd, true)
	selected(next)
	if _, err := conn.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	var b [16]byte
	if n, err := next.Read(b[:]); err != nil || string(b[:n]) != "data" {
		t.Fatal("ICE write missed new address", err)
	}
	check(old, "testpeer", pwd, true, ice.Nomination(1))
	selected(old)
}

func TestBulkPressure(t *testing.T) {
	c := &peer{data: new(webrtc.DataChannel)}
	p := &Player{conn: c}
	p.queued.Store(64 << 10)
	for _, tc := range []struct {
		rtt   float64
		limit int
		slow  bool
	}{
		{0, 64 << 10, false},
		{0.15, 64 << 10, false},
		{0.19, 64 << 10, false},
		{0.21, 16 << 10, true},
		{0, 16 << 10, true},
		{0.16, 64 << 10, false},
		{0.09, 64 << 10, false},
		{0.15, 16 << 10, true},
	} {
		c.sampleRTT(tc.rtt, time.Time{})
		if p.batchLimit() != tc.limit || p.Backlogged() != tc.slow {
			t.Fatalf("RTT %v, batch limit %d, backlogged %t", tc.rtt, p.batchLimit(), p.Backlogged())
		}
	}
}

type frameRecorder struct {
	buffered, threshold uint64
	frames              [][]byte
}

func (r *frameRecorder) BufferedAmount() uint64                 { return r.buffered }
func (r *frameRecorder) SetBufferedAmountLowThreshold(n uint64) { r.threshold = n }
func (r *frameRecorder) Send(b []byte) error {
	r.frames = append(r.frames, bytes.Clone(b))
	return nil
}

func TestSlowModeEndsOnALongerPath(t *testing.T) {
	c, now := new(peer), time.Now()
	c.sampleRTT(.02, now)
	for second := range 60 {
		now = now.Add(1001 * time.Millisecond)
		c.sampleRTT(.1, now)
		if second < 10 && !c.slow.Load() {
			t.Fatal("a short queue moved the baseline")
		}
	}
	if c.slow.Load() {
		t.Fatal("still slow a minute after the path changed")
	}
}

func TestPacedFrames(t *testing.T) {
	for _, tc := range []struct {
		size, segment, frames int
		pace                  bool
	}{
		{2*pacedSegment + 1, frameSize - 1, 1, false},
		{2*pacedSegment + 1, frameSize - 1, 3, true},
		{2*pacedSegment + 1, 1024, 9, true},
		{255*pacedSegment + 1, frameSize - 1, 255, true},
	} {
		c := &peer{segment: tc.segment}
		r := new(frameRecorder)
		data := bytes.Repeat([]byte{7}, tc.size)
		n, err := c.sendFrames(r, data, tc.pace)
		if err != nil || n != tc.size || len(r.frames) != tc.frames || r.threshold != 0 {
			t.Fatalf("%+v: wrote %d bytes in %d frames, threshold %d: %v", tc, n, len(r.frames), r.threshold, err)
		}
		for i, f := range r.frames {
			if len(f) > tc.segment+1 || int(f[0]) != tc.frames-i-1 || !bytes.HasPrefix(data, f[1:]) {
				t.Fatalf("bad frame %d for %+v", i, tc)
			}
			data = data[len(f)-1:]
		}
		if len(data) != 0 {
			t.Fatal("missing data")
		}
	}
}

func TestPacedWriterWaitsForACKOrClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, abort := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			c := &peer{ctx: ctx, segment: frameSize - 1, drained: make(chan struct{}, 1)}
			r := &frameRecorder{buffered: lowWater + 1}
			done := make(chan error, 1)
			c.drained <- struct{}{} // A previous ACK may have left a notification.
			go func() { _, err := c.sendFrames(r, []byte{1}, true); done <- err }()
			synctest.Wait()
			if len(r.frames) != 0 || r.threshold != lowWater {
				t.Fatal("sent before the buffer drained")
			}
			if abort {
				cancel()
			} else {
				r.buffered = lowWater
				c.drained <- struct{}{}
			}
			err := <-done
			cancel()
			if r.threshold != 0 || abort && (!errors.Is(err, net.ErrClosed) || len(r.frames) != 0) || !abort && (err != nil || len(r.frames) != 1) {
				t.Fatalf("abort %t, %d frames, threshold %d, error %v", abort, len(r.frames), r.threshold, err)
			}
		}
	})
}

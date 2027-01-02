package bedrock

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/sctp"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestEndedNamesTheCause(t *testing.T) {
	l := testListener(t, 27503, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ended := make(chan string, 1)
	go func() {
		p, err := l.Accept()
		if err == nil {
			err = p.StartJavaGame(ctx, minecraft.GameData{EntityRuntimeID: 1, EntityUniqueID: 1, WorldName: "Flat", ChunkRadius: 4}, nil)
		}
		if err == nil {
			err = p.WritePacket(flatChunk())
		}
		if err == nil {
			err = p.Spawn()
		}
		for err == nil {
			_, err = p.ReadPacket()
		}
		if p == nil {
			ended <- err.Error()
			return
		}
		ended <- p.Ended()
	}()
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Local Test"}}
	c, err := d.DialContextNetwork(ctx, clientNetwork(t), "http://"+l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.WritePacket(&packet.PacketViolationWarning{Severity: 2, PacketID: 58, ViolationContext: "bad\nchunk"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	_ = c.Close()
	select {
	case got := <-ended:
		t.Log(got)
		if !strings.Contains(got, `its game rejected packet 58, severity 2, "bad\nchunk"`) || strings.Contains(got, "<nil>") {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal("the connection did not end")
	}
}

// The cause comes from a debug line of Pion. This fails if an update changes that line.
func TestStreamEndCause(t *testing.T) {
	a, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27504}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27505})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27505}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27504})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var end atomic.Pointer[string]
	accepted := make(chan *sctp.Association, 1)
	go func() {
		s, _ := sctp.Server(sctp.Config{NetConn: a, LoggerFactory: streamLogs{logging.NewDefaultLoggerFactory(), &end}})
		accepted <- s
	}()
	c, err := sctp.Client(sctp.Config{NetConn: b, LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		t.Fatal(err)
	}
	s := <-accepted
	if s == nil {
		t.Fatal("the server did not accept the stream")
	}
	defer s.Close()
	c.Abort("bye")
	if _, err := s.AcceptStream(); err == nil {
		t.Fatal("the stream stayed open")
	}
	if got := end.Load(); got == nil || !strings.Contains(*got, "bye") {
		t.Fatal(got)
	} else {
		t.Log(*got)
	}
}

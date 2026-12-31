package session

import (
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestLatencyReplies(t *testing.T) {
	rules := bedrockRules{t: t}
	var packets []packet.Packet
	s := &session{ready: true, handlers: map[reflect.Type][]func(any){}, writePacket: func(pk packet.Packet) error { rules.check(pk); packets = append(packets, pk); return nil }}
	u := ui{forms: forms{session: s}}
	u.installLatency()
	s.dispatch(java.KeepAlive{ID: -123})
	server := packets[0].(*packet.NetworkStackLatency)
	u.command("ping")
	ping := packets[1].(*packet.NetworkStackLatency)
	if u.javaID != -123 || server.Timestamp == ping.Timestamp || u.keepAlive.matches(server) {
		t.Fatal(server, ping)
	}
	for _, stamp := range []int64{server.Timestamp, server.Timestamp / 1_000_000, server.Timestamp * 1_000_000} {
		if !u.keepAlive.matches(&packet.NetworkStackLatency{Timestamp: stamp}) {
			t.Fatal(stamp)
		}
	}
	s.dispatch(&packet.NetworkStackLatency{Timestamp: -server.Timestamp})
	s.dispatch(&packet.NetworkStackLatency{Timestamp: ping.Timestamp / 1_000_000})
	s.dispatch(&packet.NetworkStackLatency{Timestamp: ping.Timestamp})
	if len(packets) != 3 || u.keepAlive.token == 0 || u.ping.token != 0 {
		t.Fatal(packets)
	}
	s.dispatch(java.Reconfiguring{})
	s.dispatch(&packet.NetworkStackLatency{Timestamp: server.Timestamp})
	if u.keepAlive.token != 0 {
		t.Fatal("stale keepalive")
	}
}

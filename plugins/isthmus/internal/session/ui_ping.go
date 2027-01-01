package session

import (
	"fmt"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type roundTrip struct {
	token int64
	sent  time.Time
}

func (p roundTrip) matches(r *packet.NetworkStackLatency) bool {
	// Inventory probes are negative. Bedrock builds echo different time units, and 1.26.71 leaves
	// NeedsResponse set in its answer, so only the token tells whose it is.
	return p.token > 0 && (r.Timestamp == p.token || r.Timestamp == p.token*1_000_000 || r.Timestamp == p.token*1_000_000_000_000)
}

type latency struct {
	sequence        int64
	ping, keepAlive roundTrip
	javaID          int64
}

func (u *ui) probe() roundTrip {
	u.sequence = u.sequence%8_000_000 + 1
	p := roundTrip{token: u.sequence + 1000, sent: time.Now()}
	u.send(&packet.NetworkStackLatency{Timestamp: p.token * 1_000_000, NeedsResponse: true})
	return p
}

func (u *ui) installLatency() {
	s := u.session
	reply := func() {
		if u.keepAlive.token != 0 {
			u.keepAlive = roundTrip{}
			u.forward(u.java.KeepAlive(u.javaID))
		}
	}
	on(s, func(e java.KeepAlive) {
		reply()
		if !s.ready {
			s.forward(s.java.KeepAlive(e.ID))
			return
		}
		u.javaID = e.ID
		u.keepAlive = u.probe()
	})
	on(s, func(r *packet.NetworkStackLatency) {
		if u.keepAlive.matches(r) {
			reply()
		}
		if u.ping.matches(r) {
			u.notice(fmt.Sprintf("Ping: %d ms", time.Since(u.ping.sent).Milliseconds()))
			u.ping = roundTrip{}
		}
	})
	on(s, func(tick) {
		// A client that ignores stack pings should not lose its Java connection.
		if u.keepAlive.token != 0 && time.Since(u.keepAlive.sent) >= 3*time.Second {
			reply()
		}
	})
	on(s, func(java.Respawn) { reply() })
	on(s, func(java.Reconfiguring) { u.keepAlive = roundTrip{} })
	on(s, func(worldReset) { u.ping = roundTrip{} })
}

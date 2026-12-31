//go:build linux

package plugins

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *server) history(b *bot, stage string) {
	s.t.Helper()
	s.command("touchstone player ." + b.name)
	line := s.wait("Ever:")
	s.t.Log(stage, line)
	if !strings.Contains(line, "Ever: nothing") {
		s.t.Errorf("Touchstone after %s: %s", stage, line)
	}
}

func TestPluginRecovery(t *testing.T) {
	s := start(t)
	b := join(t, "Mira")
	say := func(msg string) { b.write(&packet.Text{TextType: packet.TextTypeChat, Message: msg}); b.text(msg) }
	say("initial")
	s.history(b, "login")
	pid := s.restart()
	say("after-handoff")
	s.crash(pid)
	s.wait("Holding 1 players through the crash")
	until(b, func(p *packet.ChangeDimension) bool { return p.Dimension == 1 })
	until(b, func(p *packet.ChangeDimension) bool { return p.Dimension == 0 })
	until(b, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
	say("after-recovery")
	s.history(b, "recovery")
	s.verifyLoads(3)
}

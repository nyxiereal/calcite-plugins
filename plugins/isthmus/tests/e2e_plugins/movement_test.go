//go:build linux

package plugins

import (
	"fmt"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *server) tp(b *bot, x, y, z, yaw, pitch float32) {
	b.t.Helper()
	b.stage = ""
	s.command(fmt.Sprintf("tp .%s %f %f %f %f %f", b.name, x, y, z, yaw, pitch))
	b.pos = until(b, func(p *packet.MovePlayer) bool {
		return p.EntityRuntimeID == 1 && p.Position.Sub(mgl32.Vec3{x, y + 1.62, z}).Len() < .001
	}).Position
	b.yaw, b.pitch, b.ack = yaw, pitch, true
}

func (b *bot) sample(flags ...int) *packet.PlayerAuthInput {
	b.tick++
	p := input(b.pos, b.tick)
	p.Yaw, p.HeadYaw, p.Pitch = b.yaw, b.yaw, b.pitch
	if b.ack {
		p.InputData.Set(packet.InputFlagHandledTeleport)
		b.ack = false
	}
	for _, f := range flags {
		p.InputData.Set(f)
	}
	if now := p.InputData.Load(packet.InputFlagSneaking); now != b.sneaking {
		if now {
			p.InputData.Set(packet.InputFlagStartSneaking)
		} else {
			p.InputData.Set(packet.InputFlagStopSneaking)
		}
		b.sneaking = now
	}
	return p
}

// The tick source runs independently of the server, like the Bedrock client.
func ticks(count int, step func(int)) {
	tick := time.NewTicker(time.Second / 20)
	defer tick.Stop()
	for i := range count {
		<-tick.C
		step(i)
	}
}

func (b *bot) stand(n int, flags ...int) {
	ticks(n, func(int) { b.write(b.sample(flags...)) })
}

func (s *server) checkpoint(b *bot, stage string) {
	b.t.Helper()
	b.stage = stage
	s.command("say checkpoint-" + stage)
	b.text("checkpoint-" + stage)
	s.history(b, stage)
	b.stage = ""
}

func (s *server) at(b *bot) {
	b.t.Helper()
	s.confirm(b, fmt.Sprintf("entity @a[name=.%s,x=%.3f,y=%.3f,z=%.3f,distance=..0.15]", b.name, b.pos[0], b.pos[1]-1.62, b.pos[2]))
}

func TestTouchstoneMotion(t *testing.T) {
	s := start(t)
	b := join(t, "Walker")
	s.tp(b, .5, -60, .5, 0, 0)
	b.stand(3)
	for _, phase := range []struct {
		name   string
		speed  float32
		sprint bool
	}{
		{"walk", .20, false}, {"sprint", .275, true},
	} {
		b.stage = phase.name

		ticks(32, func(i int) {
			b.pos[2] += phase.speed
			p := b.sample(packet.InputFlagUp)
			if phase.sprint {
				p.InputData.Set(packet.InputFlagSprinting)
			}
			b.write(p)
		})
		b.stand(4)
		s.at(b)
		s.checkpoint(b, phase.name)
	}
	b.stage = "jump"
	for range 3 {
		speed := float32(.42)
		ticks(12, func(i int) {
			b.pos[1] = max(-58.38, b.pos[1]+speed)
			speed = (speed - .08) * .98
			p := b.sample(packet.InputFlagUp)
			if i == 0 {
				p.InputData.Set(packet.InputFlagStartJumping)
				p.InputData.Set(packet.InputFlagJumping)
			}
			if b.pos[1] > -58.38 {
				p.InputData.Unset(packet.InputFlagVerticalCollision)
			}
			b.write(p)
		})
		b.stand(3)
	}
	s.at(b)
	s.checkpoint(b, "jump")
	s.command("fill 4 -60 0 4 -55 0 stone")
	s.command("fill 3 -60 0 3 -55 0 ladder[facing=west]")
	s.tp(b, 3.5, -60, .5, -90, 0)
	b.stage = "ladder"
	ticks(24, func(int) {
		b.pos[1] += .12
		p := b.sample(packet.InputFlagUp, packet.InputFlagHorizontalCollision)
		p.InputData.Unset(packet.InputFlagVerticalCollision)
		b.write(p)
	})
	b.stand(3, packet.InputFlagSneaking)
	s.at(b)
	s.checkpoint(b, "ladder")
	s.command("fill 8 -60 0 10 -58 12 water")
	s.tp(b, 9.5, -59, .5, 0, 0)
	b.stage = "swimming"
	ticks(26, func(i int) {
		b.pos[2] += .14
		p := b.sample(packet.InputFlagUp, packet.InputFlagSprinting)
		if i == 0 {
			p.InputData.Set(packet.InputFlagStartSwimming)
		}
		p.InputData.Unset(packet.InputFlagVerticalCollision)
		b.write(p)
	})
	b.stand(3, packet.InputFlagStopSwimming)
	s.at(b)
	s.checkpoint(b, "swimming")
}

func TestTouchstoneLag(t *testing.T) {
	s := start(t)
	b := join(t, "Delayed")
	s.tp(b, .5, -60, .5, 0, 0)
	b.stand(4)
	b.stage = "lag"
	// Retain every input and deliver four at once to simulate ordered delivery after jitter.
	var burst []*packet.PlayerAuthInput
	ticks(32, func(int) {
		b.pos[2] += .2
		burst = append(burst, b.sample(packet.InputFlagUp))
		if len(burst) == 4 {
			for _, pending := range burst {
				check(t, b.WritePacket(pending))
			}
			check(t, b.Flush())
			burst = nil
		}
	})
	b.stand(8)
	s.at(b)
	s.checkpoint(b, "lag")
}

func TestTouchstoneStall(t *testing.T) {
	s := start(t)
	b := join(t, "Stalled")
	s.tp(b, .5, -60, .5, 0, 0)
	b.stand(4)
	b.stage = "stall"
	var burst []*packet.PlayerAuthInput
	ticks(40, func(int) {
		b.pos[2] += .2
		burst = append(burst, b.sample(packet.InputFlagUp))
	})
	for _, p := range burst {
		check(t, b.WritePacket(p))
	}
	check(t, b.Flush())
	ticks(44, func(int) {
		b.pos[2] += .2
		b.write(b.sample(packet.InputFlagUp))
	})
	b.stand(4)
	s.at(b)
	s.checkpoint(b, "stall")
}

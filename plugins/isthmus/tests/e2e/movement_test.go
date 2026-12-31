package e2e

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestTerrain(t *testing.T) {
	s := start(t)
	walker := join(t, "Walker")
	watcher := join(t, "Watcher")
	id := watcher.see(".Walker")
	walker.see(".Watcher")
	for _, line := range []string{
		"setblock 1 -60 0 oak_slab",
		"setblock 2 -60 0 oak_stairs[facing=east]",
		"fill 3 -60 0 7 -60 0 stone",
		"setblock 4 -59 0 oak_door[half=lower,facing=east,open=true]",
		"setblock 4 -58 0 oak_door[half=upper,facing=east,open=true]",
		"fill 8 -59 0 8 -55 0 stone",
		"fill 7 -59 0 7 -55 0 ladder[facing=west]",
		"setblock 6 -59 0 water",
		"tp .Walker 0.5 -60 0.5",
	} {
		s.command(line)
	}
	until(walker, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == 1 && p.Position[0] == .5 })
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var n uint64
	walk := func(x, y float32) {
		<-tick.C
		n++
		p := input(mgl32.Vec3{x, y + 1.62, .5}, n)
		p.Yaw = -90
		p.InputData.Set(packet.InputFlagUp)
		if n == 1 {
			p.InputData.Set(packet.InputFlagHandledTeleport)
		}
		walker.write(p)
	}
	for i := 5; i <= 75; i += 2 {
		x := float32(i) / 10
		y := float32(-60)
		switch {
		case x > 2.2:
			y++
		case x > .7:
			y += .5
		}
		walk(x, y)
	}
	for i := 1; i <= 8; i++ {
		walk(7.5, -59+float32(i)/8)
	}
	until(watcher, func(p *packet.MovePlayer) bool {
		return p.EntityRuntimeID == id && math.Abs(float64(p.Position[0]-7.5)) < .01 && math.Abs(float64(p.Position[1]+56.38)) < .01
	})
	s.command("say checkpoint")
	check(t, walker.SetReadDeadline(time.Now().Add(5*time.Second)))
	for {
		p, err := walker.ReadPacket()
		check(t, err)
		switch v := p.(type) {
		case *packet.MovePlayer:
			if v.EntityRuntimeID == 1 {
				t.Errorf("unexpected correction %v", v.Position)
			}
		case *packet.Text:
			if strings.Contains(v.Message, "checkpoint") {
				return
			}
		}
	}
}

func TestWalkingTeleport(t *testing.T) {
	s := start(t)
	a := join(t, "Walker")
	b := join(t, "Witness")
	id := b.see(".Walker")
	pos := a.GameData().PlayerPosition
	ticker := time.NewTicker(time.Second / 20)
	defer ticker.Stop()
	for i := 1; i <= 12; i++ {
		<-ticker.C
		pos[0] += .1
		a.write(input(pos, uint64(i)))
		if i == 4 {
			s.command("tp .Walker 22.5 -60 0.5")
		}
	}
	until(a, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == 1 && p.Position[0] == 22.5 })
	until(b, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == id && p.Position[0] == 22.5 })
	// Input sent before the client saw the teleport must not undo the command.
	s.command("execute if entity @a[name=.Walker,x=22,y=-60,z=0,distance=..1] run say teleport-ok")
	a.text("teleport-ok")
	next := input(mgl32.Vec3{22.75, -58.38, .5}, 13)
	next.InputData.Set(packet.InputFlagHandledTeleport)
	a.write(next)
	until(b, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == id && p.Position[0] == 22.75 })
}

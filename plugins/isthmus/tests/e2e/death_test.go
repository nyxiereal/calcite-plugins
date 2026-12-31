package e2e

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDeadRecovery(t *testing.T) {
	for _, mode := range []string{"crash", "rejoin"} {
		t.Run(mode, func(t *testing.T) {
			s := start(t)
			a := join(t, "Lost")
			s.command("kill .Lost")
			until(a, func(p *packet.Respawn) bool { return p.State == packet.RespawnStateSearchingForSpawn })
			s.command("save-all flush")
			s.command("say saved")
			a.text("saved")
			if mode == "crash" {
				s.crash(s.child())
				s.wait("The server crashed, so it was started again")
				until(a, func(pk packet.Packet) bool {
					switch p := pk.(type) {
					case *packet.ChangeDimension, *packet.PlayStatus:
						t.Fatalf("dismissed death screen with %T", pk)
					case *packet.UpdateAttributes:
						for _, attr := range p.Attributes {
							if p.EntityRuntimeID == 1 && attr.Name == "minecraft:health" && attr.Value == 0 {
								return true
							}
						}
					}
					return false
				})
			} else {
				check(t, a.Close())
				s.count(0)
				a = join(t, "Lost")
				until(a, func(*packet.DeathInfo) bool { return true })
				until(a, func(p *packet.ActorEvent) bool {
					return p.EntityRuntimeID == 1 && p.EventType == packet.ActorEventDeath
				})
				until(a, func(p *packet.Respawn) bool { return p.State == packet.RespawnStateSearchingForSpawn })
			}
			a.write(&packet.Respawn{EntityRuntimeID: 1, State: packet.RespawnStateClientReadyToSpawn})
			until(a, func(p *packet.Respawn) bool { return p.State == packet.RespawnStateReadyToSpawn })
			s.command("execute as .Lost if entity @s[nbt={Health:20.0f}] run say revived")
			a.text("revived")
		})
	}
}

func TestDimensionView(t *testing.T) {
	s := start(t)
	a := join(t, "View")
	s.command(`bossbar add test:view "Watch"`)
	s.command("bossbar set test:view players @a")
	bar := func(p *packet.BossEvent) bool {
		return p.EventType == packet.BossEventShow && p.BossBarTitle == "Watch"
	}
	until(a, bar)
	s.command("tp .View 10.5 -60 .5 10 30")
	until(a, func(p *packet.MovePlayer) bool { return p.Pitch == 30 })
	s.command("save-all flush")
	s.command("say saved")
	a.text("saved")
	s.crash(s.child())
	for _, dimension := range []int32{0, 1, 0} {
		if dimension == 1 {
			s.command("execute in minecraft:the_nether run tp .View .5 90 .5 10 30")
		}
		change := until(a, func(p *packet.ChangeDimension) bool { return p.Dimension == dimension })
		a.write(&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeStart, LoadingScreenID: change.LoadingScreenID})
		until(a, func(p *packet.PlayStatus) bool { return p.Status == packet.PlayStatusPlayerSpawn })
		a.write(&packet.PlayerAction{ActionType: protocol.PlayerActionDimensionChangeDone, EntityRuntimeID: 1})
		a.write(&packet.ServerBoundLoadingScreen{Type: packet.LoadingScreenTypeEnd, LoadingScreenID: change.LoadingScreenID})
		move := until(a, func(p *packet.MovePlayer) bool { return p.EntityRuntimeID == 1 })
		if move.Pitch != 30 {
			t.Fatal("lost pitch", move.Pitch)
		}
		until(a, bar)
		if dimension == 1 {
			s.command("execute in minecraft:overworld run tp .View .5 -60 .5 10 30")
		}
	}
}

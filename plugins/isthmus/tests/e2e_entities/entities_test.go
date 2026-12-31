//go:build linux

package e2e_entities

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *server) spawn(name string) uint64 { s.t.Helper(); return s.spawnActor(name).EntityRuntimeID }

func (s *server) spawnActor(name string) *packet.AddActor {
	s.t.Helper()
	s.command("execute at " + s.identity.Name + " run summon " + name + " ~ ~ ~2 {NoAI:1b,Silent:1b,PersistenceRequired:1b}")
	expected := "minecraft:" + name
	if name == "oak_boat" {
		expected = "minecraft:boat"
	}
	var spawn *packet.AddActor
	s.until(expected, func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.AddActor); ok && e.EntityType == expected {
			spawn = e
			return true
		}
		return false
	})
	return spawn
}

func (s *server) action(id uint64, kind int32) {
	s.t.Helper()
	check(s.t, s.bed.WritePacket(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: kind, TargetEntityRuntimeID: id}}))
}

func (s *server) attack(id uint64) {
	s.t.Helper()
	s.action(id, p.UseItemOnEntityActionAttack)
	s.until(fmt.Sprintf("hurt %d", id), func(pk packet.Packet) bool {
		e, ok := pk.(*packet.ActorEvent)
		return ok && e.EventType == packet.ActorEventHurt && e.EntityRuntimeID == id
	})
}

func TestCombatAndRiding(t *testing.T) {
	s := start(t)
	moves := s.javaPlayer()
	var fighter uint64
	s.until("Java player", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.AddPlayer); ok && e.Username == "JavaFighter" {
			fighter = e.EntityRuntimeID
			return true
		}
		return false
	})
	zombie := s.spawn("zombie")
	s.attack(zombie)
	s.command("kill @e[type=zombie]")
	mount := s.spawnActor("oak_boat")
	boat := mount.EntityRuntimeID
	s.action(boat, p.UseItemOnEntityActionInteract)
	link := func(kind byte) {
		s.until(fmt.Sprintf("vehicle link %d to %d", kind, boat), func(pk packet.Packet) bool {
			e, ok := pk.(*packet.SetActorLink)
			return ok && e.EntityLink.Type == kind && e.EntityLink.RiddenEntityUniqueID == int64(boat) && e.EntityLink.RiderEntityUniqueID == 1
		})
	}
	link(p.EntityLinkRider)
	flags := p.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagClientPredictedVehicle)
	flags.Set(packet.InputFlagHandledTeleport)
	flags.Set(packet.InputFlagUp)
	target := mount.Position
	target[2] += .25
	check(t, s.bed.WritePacket(&packet.PlayerAuthInput{Tick: 1, InputMode: packet.InputModeMouse, InputData: flags, Position: target, VehicleRotation: p.Option(mgl32.Vec2{0, mount.Yaw}), ClientPredictedVehicle: p.Option(int64(boat))}))
	deadline := time.After(4 * time.Second)
steering:
	for {
		select {
		case move := <-moves:
			if uint64(uint32(move.EntityID))+2 == boat && float32(move.Pos.Z) >= target[2]-.01 {
				break steering
			}
		case <-deadline:
			t.Fatal("Java observer did not see boat move")
		}
	}

	check(t, s.bed.WritePacket(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: boat}))
	link(p.EntityLinkRemove)
	s.command("execute at " + s.identity.Name + " run tp JavaFighter ~ ~ ~2")
	s.until("Java teleport", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.MovePlayer)
		return ok && e.EntityRuntimeID == fighter
	})
	s.attack(fighter)
}

func TestMobFarm(t *testing.T) {
	s := start(t)
	s.command("gamemode creative " + s.identity.Name)
	expected := map[string]int{}
	total := 0
	for id := range entity.TypeCount {
		typ, _ := entity.Lookup(id)
		if !typ.Mob() {
			continue
		}
		x, z := total%12-6, total/12+5
		s.command(fmt.Sprintf("execute at %s run summon %s ~%d ~ ~%d {NoAI:1b,Silent:1b,Invulnerable:1b,PersistenceRequired:1b}", s.identity.Name, typ.Java, x, z))
		expected[typ.Bedrock]++
		total++
	}
	t.Log("summoned", total, "mob types")
	defer func() {
		if len(expected) > 0 {
			t.Log("missing", expected)
		}
	}()
	s.until("all mob types", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.AddActor); ok && expected[e.EntityType] > 0 {
			expected[e.EntityType]--
			if expected[e.EntityType] == 0 {
				delete(expected, e.EntityType)
			}
		}
		return len(expected) == 0
	})
}

func TestDense(t *testing.T) {
	s := start(t)
	s.command("gamemode creative " + s.identity.Name)
	for i := range 300 {
		s.command(fmt.Sprintf("execute at %s run summon pig ~%d ~ ~%d {NoAI:1b,Silent:1b,PersistenceRequired:1b,Tags:[dense]}", s.identity.Name, i%20-10, i/20+2))
	}
	ids := map[uint64]bool{}
	s.until("300 pigs", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.AddActor); ok && e.EntityType == "minecraft:pig" {
			ids[e.EntityRuntimeID] = true
		}
		return len(ids) == 300
	})
	start := time.Now()
	s.command("execute as @e[tag=dense] at @s run tp @s ~ ~ ~1")
	moves, count := 0, 0
	moved := map[uint64]bool{}
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case pk, ok := <-s.packets:
			if !ok {
				t.Fatal("Bedrock disconnected")
			}
			count++
			if e, ok := pk.(*packet.MoveActorDelta); ok && ids[e.EntityRuntimeID] {
				moved[e.EntityRuntimeID] = true
				moves++
			}
		case <-timer.C:
			elapsed := time.Since(start)
			t.Logf("300 pigs, one teleport each, %.2fs: %d packets, %d actor moves, %.1f packets/s", elapsed.Seconds(), count, moves, float64(count)/elapsed.Seconds())
			if len(moved) != 300 {
				t.Fatalf("%d distinct pigs moved", len(moved))
			}
			return
		}
	}
}

func TestEffects(t *testing.T) {
	s := start(t)
	s.command("effect give " + s.identity.Name + " speed 60 1")
	s.until("own effect", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.MobEffect)
		return ok && e.EntityRuntimeID == 1 && e.EffectType == packet.EffectSpeed && e.Amplifier == 1
	})
	s.command("execute at " + s.identity.Name + " run playsound minecraft:block.note_block.harp master @a")
	s.until("sound", func(pk packet.Packet) bool { e, ok := pk.(*packet.PlaySound); return ok && e.SoundName == "note.harp" })
	s.command("execute at " + s.identity.Name + " run particle minecraft:heart ~ ~1 ~")
	s.until("particle", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.SpawnParticleEffect)
		return ok && strings.Contains(e.ParticleName, "heart")
	})
}

func TestEquipmentAndPickup(t *testing.T) {
	s := start(t)
	stand := s.spawn("armor_stand")
	s.command("item replace entity @e[type=armor_stand,limit=1] armor.head with diamond_helmet")
	s.until("equipped helmet", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.MobArmourEquipment)
		return ok && e.EntityRuntimeID == stand && e.Helmet.Stack.Count == 1
	})
	s.command("execute at " + s.identity.Name + " run summon item ~ ~ ~ {Item:{id:\"minecraft:apple\",count:1},PickupDelay:10s}")
	var drop uint64
	s.until("dropped apple", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.AddItemActor)
		if ok && e.Item.Stack.Count == 1 {
			drop = e.EntityRuntimeID
			return true
		}
		return false
	})
	s.until("item pickup", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.TakeItemActor)
		return ok && e.ItemEntityRuntimeID == drop && e.TakerEntityRuntimeID == 1
	})
}

func TestFrameRotation(t *testing.T) {
	s := start(t)
	at := "execute at " + s.identity.Name + " run "
	s.command(at + "setblock ~ ~1 ~3 stone")
	s.command(at + `summon item_frame ~ ~1 ~2 {Facing:2b,Item:{id:"minecraft:apple",count:1},ItemRotation:3b}`)
	var pos p.BlockPos
	frame := func(angle float32) {
		s.until("item frame", func(pk packet.Packet) bool {
			e, ok := pk.(*packet.BlockActorData)
			if ok && e.NBTData["id"] == "ItemFrame" && e.NBTData["Item"] != nil && e.NBTData["ItemRotation"] == angle {
				pos = e.Position
				return true
			}
			return false
		})
	}
	frame(135)
	check(t, s.bed.WritePacket(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: pos, BlockFace: 2, ClickedPosition: mgl32.Vec3{.5, .5, .5}}}))
	frame(180)
}

func TestSpectator(t *testing.T) {
	s := start(t)
	s.spawn("pig")
	s.command("gamemode spectator " + s.identity.Name)
	s.command("spectate @e[type=pig,limit=1] " + s.identity.Name)
	s.until("spectator camera", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.CameraInstruction); ok {
			_, set := e.Set.Value()
			return set
		}
		return false
	})
	s.command("kill @e[type=pig]")
	s.until("restore player camera", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.CameraInstruction); ok {
			clear, _ := e.Clear.Value()
			return clear
		}
		return false
	})
}

func TestHologram(t *testing.T) {
	s := start(t)
	s.command("execute at " + s.identity.Name + ` run summon text_display ~ ~1 ~2 {text:"Alpha\\nBeta",billboard:"center"}`)
	var id uint64
	s.until("display text", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.PrimitiveShapes); ok {
			for _, shape := range e.Shapes {
				if text, ok := shape.ExtraShapeData.(*p.TextShape); ok && strings.Contains(text.Text, "Alpha") && strings.Contains(text.Text, "Beta") {
					id = shape.NetworkID
					return true
				}
			}
		}
		return false
	})
	s.command("kill @e[type=text_display]")
	s.until("clear display", func(pk packet.Packet) bool {
		if e, ok := pk.(*packet.PrimitiveShapes); ok {
			for _, shape := range e.Shapes {
				_, set := shape.Type.Value()
				if shape.NetworkID == id && !set {
					return true
				}
			}
		}
		return false
	})
}

func TestTouchPrompt(t *testing.T) {
	s := start(t)
	cow := s.spawn("cow")
	s.command("item replace entity " + s.identity.Name + " weapon.mainhand with bucket")
	hover := func(id uint64, expected string) {
		check(t, s.bed.WritePacket(&packet.Interact{ActionType: packet.InteractActionMouseOverEntity, TargetEntityRuntimeID: id}))
		s.until("interact text "+expected, func(pk packet.Packet) bool {
			e, ok := pk.(*packet.SetActorData)
			return ok && e.EntityRuntimeID == 1 && e.EntityMetadata[p.EntityDataKeyInteractText] == expected
		})
	}
	hover(cow, "action.interact.milk")
	hover(0, "")
}

func TestPigSteering(t *testing.T) {
	s := start(t)
	moves := s.javaPlayer()
	s.until("observer", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.AddPlayer)
		return ok && e.Username == "JavaFighter"
	})
	pig := s.spawnActor("pig")
	s.command("item replace entity @e[type=pig,limit=1] saddle with saddle")
	s.command("item replace entity " + s.identity.Name + " weapon.mainhand with carrot_on_a_stick")
	s.command("ride " + s.identity.Name + " mount @e[type=pig,limit=1]")
	s.until("rider", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.SetActorLink)
		return ok && e.EntityLink.Type == p.EntityLinkRider && e.EntityLink.RiddenEntityUniqueID == pig.EntityUniqueID && e.EntityLink.RiderEntityUniqueID == 1
	})
	flags := p.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagHandledTeleport)
	flags.Set(packet.InputFlagUp)
	check(t, s.bed.WritePacket(&packet.PlayerAuthInput{Tick: 1, InputMode: packet.InputModeMouse, InputData: flags, Position: pig.Position}))
	deadline := time.After(4 * time.Second)
	for {
		select {
		case move := <-moves:
			if uint64(uint32(move.EntityID))+2 == pig.EntityRuntimeID && float32(move.Pos.Z) > pig.Position[2]+.01 {
				return
			}
		case <-deadline:
			t.Fatal("Java observer did not see the saddled pig move")
		}
	}
}

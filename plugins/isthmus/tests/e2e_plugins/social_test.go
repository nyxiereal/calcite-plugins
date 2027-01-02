//go:build linux

package plugins

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *bot) command(cmd string) {
	b.t.Helper()
	b.write(&packet.CommandRequest{CommandLine: "/" + cmd, CommandOrigin: p.CommandOrigin{UUID: uuid.New()}})
}

func (s *server) equip(b *bot, name string, count int32) {
	b.t.Helper()
	b.t.Log("equip", name)
	s.command(fmt.Sprintf("item replace entity .%s weapon.mainhand with %s %d", b.name, name, count))
	b.held(name, count)
}
func (b *bot) held(name string, count int32) {
	b.t.Helper()
	var want p.ItemInstance
	if name != "air" {
		id, ok := items.JavaID("minecraft:" + name)
		if !ok {
			b.t.Fatal(name)
		}
		item, err := (items.Context{}).Bedrock(items.Stack{ID: id, Count: count}, 1)
		check(b.t, err)
		want = item
	}
	until(b, func(pk packet.Packet) bool {
		var item p.ItemInstance
		switch k := pk.(type) {
		case *packet.InventoryContent:
			if k.WindowID != 0 || len(k.Content) == 0 {
				return false
			}
			item = k.Content[0]
		case *packet.InventorySlot:
			if k.WindowID != 0 || k.Slot != 0 {
				return false
			}
			item = k.NewItem
		default:
			return false
		}
		if item.Stack.NetworkID != want.Stack.NetworkID || item.Stack.Count != want.Stack.Count {
			return false
		}
		b.hand = item
		return true
	})
}

func (b *bot) action(id uint64, kind int32) {
	b.t.Helper()
	b.write(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: kind, TargetEntityRuntimeID: id, HeldItem: b.hand, Position: b.pos, ClickedPosition: mgl32.Vec3{0, 1, 0}}})
}

func TestPluginCommands(t *testing.T) {
	s := start(t)
	b := join(t, "Mira")
	s.tp(b, .5, -60, .5, 0, 0)
	b.stand(4)
	for _, cmd := range []struct{ name, want string }{
		{"sethome corner", "corner"}, {"vivecraft", "Vivecraft"}, {"voicechat help", "voicechat"},
	} {
		t.Log(cmd.name)
		b.command(cmd.name)
		b.text(cmd.want)
	}
	// Calcentials shows these in menus, which open once the client has the chest they hang on.
	for _, cmd := range []string{"homes", "kits"} {
		t.Log(cmd)
		b.command(cmd)
		menu := until(b, func(pk packet.Packet) bool {
			if v, ok := pk.(*packet.NetworkStackLatency); ok && v.Timestamp < 0 {
				// The real client echoes the request's flag and changes the time unit.
				b.write(&packet.NetworkStackLatency{Timestamp: v.Timestamp * 1_000_000, NeedsResponse: true})
			}
			_, ok := pk.(*packet.ContainerOpen)
			return ok
		}).(*packet.ContainerOpen)
		b.write(&packet.ContainerClose{WindowID: menu.WindowID, ContainerType: menu.ContainerType})
	}
	s.tp(b, 10.5, -60, 1.5, 0, 0)
	b.stand(3)
	b.command("home corner")
	b.pos = until(b, func(m *packet.MovePlayer) bool {
		return m.EntityRuntimeID == 1 && m.Position[0] == .5 && m.Position[2] == .5
	}).Position
	b.ack = true
	b.stand(4)
	s.checkpoint(b, "home")
	b.command("isthmus")
	until(b, func(m *packet.ModalFormRequest) bool { return strings.Contains(string(m.FormData), "Isthmus") })
	s.command(`dialog show @a {type:"minecraft:notice",title:"Plugin notice"}`)
	until(b, func(m *packet.ModalFormRequest) bool { return strings.Contains(string(m.FormData), "Plugin notice") })
	s.command("dialog clear @a")
	s.checkpoint(b, "dialog")
}

func TestPluginTeleportRequest(t *testing.T) {
	s := start(t)
	a := join(t, "Guest")
	b := join(t, "Host")
	s.tp(a, .5, -60, .5, 0, 0)
	s.tp(b, 10.5, -60, 2.5, 0, 0)
	a.stand(3)
	b.stand(3)
	a.command("tpa .Host ") // as a phone keyboard completes it
	b.text("/tpaccept")
	b.command("tpaccept  .Guest ")
	a.pos = until(a, func(m *packet.MovePlayer) bool {
		return m.EntityRuntimeID == 1 && m.Position[0] == 10.5 && m.Position[2] == 2.5
	}).Position
	a.ack = true
	a.stand(4)
	s.at(a)
	s.checkpoint(a, "tpa")
	s.history(b, "tpaccept")
}

func TestHitch(t *testing.T) {
	s := start(t)
	a := join(t, "Leader")
	b := join(t, "Guest")
	guest := a.see(".Guest")
	leader := b.see(".Leader")
	s.tp(a, .5, -60, .5, 0, 10)
	s.tp(b, .5, -60, 2.5, 180, 10)
	s.equip(a, "lead", 1)
	s.equip(b, "stick", 1)
	a.stand(3)
	b.stand(3)
	a.action(guest, p.UseItemOnEntityActionInteract)
	notice := func(b *bot, part string) {
		t.Helper()
		until(b, func(pk *packet.SetTitle) bool { return strings.Contains(pk.Text, part) })
	}
	notice(b, "offered")
	b.action(leader, p.UseItemOnEntityActionInteract)
	notice(b, "attached")
	rope := make(map[int64]bool)
	a.stand(5)
	s.command("say attached-end")
	until(a, func(pk packet.Packet) bool {
		switch m := pk.(type) {
		case *packet.AddActor:
			if m.EntityType == "minecraft:falling_block" {
				rope[m.EntityUniqueID] = true
			}
		case *packet.Text:
			return strings.Contains(m.Message, "attached-end")
		}
		return false
	})
	if len(rope) != 2 {
		t.Fatalf("got %d of 2 lead segments", len(rope))
	}
	a.stand(4, packet.InputFlagSneaking)
	until(a, func(m *packet.RemoveActor) bool {
		delete(rope, m.EntityUniqueID)
		return len(rope) == 0
	})
	s.checkpoint(a, "hitch")
	s.history(b, "attached")
}

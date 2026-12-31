//go:build linux

package inventory

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *bot) restart() int {
	b.Helper()
	b.command("restart")
	line := b.wait(") is running")
	match := regexp.MustCompile(`The new process \(([0-9]+)\) is running`).FindStringSubmatch(line)
	if len(match) != 2 {
		b.Fatal(line)
	}
	pid, err := strconv.Atoi(match[1])
	b.check(err)
	return pid
}

func (b *bot) crash(pid int) {
	b.Helper()
	b.command("save-all flush")
	b.wait("Saved the game")
	// Kill only the replacement child in this test's disposable world.
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	b.check(err)
	expected, err := os.Stat(b.dir)
	b.check(err)
	if pid <= 1 || pid == b.supervisor || !os.SameFile(cwd, expected) {
		b.Fatal("wrong child")
	}
	b.check(syscall.Kill(pid, syscall.SIGKILL))
}

func (b *bot) closeInventory() {
	b.Helper()
	b.send(&packet.ContainerClose{ContainerType: 255})
	b.until("closed inventory", func(pk packet.Packet) bool {
		b.apply(pk)
		_, ok := pk.(*packet.ContainerClose)
		return ok
	})
}

func TestCursorRecovery(t *testing.T) {
	var direct int32
	if !t.Run("Java", func(t *testing.T) { direct = javaCursor(t) }) || direct == 0 {
		return
	}
	t.Run("Bedrock", func(t *testing.T) {
		b := start(t)
		b.command("item replace entity @a hotbar.0 with diamond 8")
		b.waitSlot(0, "diamond", 8)
		b.move(0, -1, 4)
		b.verify("items entity @p hotbar.0 diamond[count=4]")
		pid := b.restart()
		b.closeInventory()
		if b.slots[0].Stack.Count != 8 {
			b.waitSlot(0, "diamond", 8)
		}
		b.verify("items entity @p hotbar.0 diamond[count=8]")
		b.move(0, -1, 4)
		b.verify("items entity @p hotbar.0 diamond[count=4]")
		b.crash(pid)
		b.until("recovered spawn", func(pk packet.Packet) bool {
			b.apply(pk)
			v, ok := pk.(*packet.PlayStatus)
			return ok && v.Status == packet.PlayStatusPlayerSpawn
		})
		b.closeInventory()
		if b.slots[0].Stack.Count != uint16(direct) {
			b.waitSlot(0, "diamond", uint16(direct))
		}
		b.verify(fmt.Sprintf("items entity @p hotbar.0 diamond[count=%d]", direct))
		t.Log("recovered diamonds", direct)
	})
}

// Repeat the split with the Java client alone. No Bedrock listener runs.
func javaCursor(t *testing.T) int32 {
	b, secret := startCalcite(t)
	c, err := java.Dial(t.Context(), java.Options{Identity: model.Identity{Name: "Control", Verified: true, UUID: uuid.New(), Address: "127.0.0.1"}, Secret: secret, Address: "127.0.0.1:27700", ViewDistance: 3})
	b.check(err)
	defer c.Close()
	var state int32
	var hot, cursor items.Stack
	loaded := false
	wait := func(what string, accept func(java.Event) bool) {
		t.Helper()
		timeout := time.After(15 * time.Second)
		for {
			select {
			case <-timeout:
				t.Fatal("waiting for", what)
			case ev, ok := <-c.Events():
				if !ok {
					t.Fatal(c.Err())
				}
				switch e := ev.(type) {
				case java.Joined:
					loaded = false
				case java.Chunk:
					if !loaded {
						b.check(c.PlayerLoaded())
						loaded = true
					}
				case java.ContainerContent:
					if e.ContainerID == 0 {
						state, hot, cursor = e.StateID, e.Items[36], e.Carried
					}
				case java.ContainerSlot:
					if e.ContainerID == 0 {
						state = e.StateID
						if e.Slot == 36 {
							hot = e.Stack
						}
					}
				case java.CursorItem:
					cursor = e.Stack
				}
				if accept(ev) {
					return
				}
			}
		}
	}
	chat := func(msg string) {
		b.check(c.Chat(msg))
		wait(msg, func(ev java.Event) bool { e, ok := ev.(java.Chat); return ok && e.Text == msg })
	}
	wait("spawn", func(java.Event) bool { return loaded })
	b.command("item replace entity @a hotbar.0 with diamond 8")
	wait("diamonds", func(java.Event) bool { return hot.Count == 8 })
	split := func() {
		half := java.HashedStack{ID: hot.ID, Count: 4}
		b.check(c.ContainerClick(java.Click{StateID: state, Slot: 36, Button: 1, Carried: half, Changed: []java.SlotChange{{Slot: 36, Stack: half}}}))
		chat("split")
		b.command("execute if items entity @p hotbar.0 diamond[count=4] run say picked-up")
		b.wait("picked-up")
	}
	split()
	pid := b.restart()
	b.check(c.ContainerClose(0))
	chat("hot")
	if hot.Count != 8 || cursor.Count != 0 {
		t.Fatal(hot, cursor)
	}
	split()
	b.crash(pid)
	wait("configuration", func(ev java.Event) bool { _, ok := ev.(java.Reconfiguring); return ok })
	loaded = false
	wait("recovered spawn", func(java.Event) bool { return loaded })
	b.check(c.ContainerClose(0))
	chat("recovered")
	if (hot.Count != 4 && hot.Count != 8) || cursor.Count != 0 {
		t.Fatal(hot, cursor)
	}
	b.command("execute if items entity @p hotbar.0 diamond[count=%d] run say verified", hot.Count)
	b.wait("verified")
	t.Log("recovered diamonds", hot.Count)
	return hot.Count
}

func TestCursorRespawn(t *testing.T) {
	b := start(t)
	b.command("gamerule keep_inventory true")
	b.command("tp @a 22 -60 0")
	b.command("item replace entity @a hotbar.0 with emerald 16")
	b.waitSlot(0, "emerald", 16)
	b.move(0, -1, 8)
	b.verify("items entity @p hotbar.0 emerald[count=8]")
	b.command("kill @a")
	b.until("death", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.Respawn)
		return ok && v.State == packet.RespawnStateSearchingForSpawn
	})
	b.send(&packet.Respawn{EntityRuntimeID: 1, State: packet.RespawnStateClientReadyToSpawn})
	ready := false
	b.until("same-world respawn", func(pk packet.Packet) bool {
		b.apply(pk)
		switch v := pk.(type) {
		case *packet.ChangeDimension, *packet.PlayStatus:
			t.Fatalf("unexpected %T during same-world respawn", pk)
		case *packet.Respawn:
			ready = v.State == packet.RespawnStateReadyToSpawn
		case *packet.MovePlayer:
			if v.EntityRuntimeID == 1 && v.Mode == packet.MoveModeReset {
				if !ready {
					t.Fatal("position reset before respawn was ready")
				}
				return true
			}
		}
		return false
	})
	b.send(&packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionRespawn})
	b.until("player alive", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ActorEvent)
		return ok && v.EntityRuntimeID == 1 && v.EventType == packet.ActorEventSpawnAlive
	})
	if slot := b.slots[0].Stack; slot.NetworkID != itemID("emerald") || slot.Count != 8 || b.cursor.Stack.Count != 0 {
		t.Fatalf("after respawn: hotbar %d x%d, cursor x%d", slot.NetworkID, slot.Count, b.cursor.Stack.Count)
	}
	// Calcite drops the cursor on death, even with keep_inventory.
	b.verify(`items entity @p hotbar.0 emerald[count=8] if entity @e[type=item,nbt={Item:{id:"minecraft:emerald",count:8}}]`)
	b.command("item replace entity @a hotbar.0 with emerald 16")
	b.waitSlot(0, "emerald", 16)
	b.move(0, -1, 8)
	b.verify("items entity @p hotbar.0 emerald[count=8]")
	b.command("execute in minecraft:the_nether run tp @a 0.5 90 0.5")
	b.until("dimension", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.ChangeDimension)
		return ok && v.Dimension == 1
	})
	b.until("nether spawn", func(pk packet.Packet) bool {
		b.apply(pk)
		v, ok := pk.(*packet.PlayStatus)
		return ok && v.Status == packet.PlayStatusPlayerSpawn
	})
	if b.slots[0].Stack.Count != 16 {
		b.waitSlot(0, "emerald", 16)
	}
	b.verify("items entity @a hotbar.0 emerald[count=16]")
}

func TestCursorDisconnect(t *testing.T) {
	for _, reason := range []string{"kick", "disconnect"} {
		t.Run(reason, func(t *testing.T) {
			b := start(t)
			b.command("item replace entity @a hotbar.0 with emerald 16")
			b.waitSlot(0, "emerald", 16)
			b.move(0, -1, 8)
			b.verify("items entity @p hotbar.0 emerald[count=8]")
			if reason == "kick" {
				b.command("kick @a")
			} else {
				b.check(b.Close())
			}
			b.wait("left the game")
			b.command(`execute if entity @e[type=item,nbt={Item:{id:"minecraft:emerald",count:8}}] run say cursor-dropped`)
			b.wait("cursor-dropped")
		})
	}
}

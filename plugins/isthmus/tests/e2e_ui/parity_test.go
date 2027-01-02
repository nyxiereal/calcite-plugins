//go:build linux

package ui

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestUIParity(t *testing.T) {
	b := start(t, false, nil)
	b.until("server help and player commands", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.AvailableCommands)
		return ok && !slices.Contains(v.EnumValues, "connectiontest") && slices.ContainsFunc(v.Commands, func(c p.Command) bool { return c.Name == "help" })
	})
	b.client("/isthmus version")
	b.until("operator check", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && strings.Contains(v.Message, "operators")
	})
	b.command("difficulty peaceful")
	difficulty := func(level uint32) {
		b.until("difficulty", func(pk packet.Packet) bool { v, ok := pk.(*packet.SetDifficulty); return ok && v.Difficulty == level })
	}
	difficulty(1)
	now := time.Now()
	b.send(&packet.ServerSettingsRequest{})
	difficulty(0)
	b.until("delayed settings", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ServerSettingsResponse)
		if !ok {
			return false
		}
		if time.Since(now) < time.Second || !strings.Contains(string(v.FormData), "Show coordinates") {
			t.Fatal(string(v.FormData))
		}
		b.send(&packet.ModalFormResponse{FormID: v.FormID, CancelReason: p.Option(byte(packet.ModalFormCancelReasonUserClosed))})
		return true
	})
	difficulty(1)
	b.command("op @a")
	b.until("operator permissions", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateAbilities)
		return ok && v.AbilityData.PlayerPermissions == packet.PermissionLevelOperator
	})
	b.until("operator commands", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.AvailableCommands)
		return ok && slices.Contains(v.EnumValues, "connectiontest")
	})
	b.client("/isthmus connectiontest")
	b.until("both connections", func(pk packet.Packet) bool {
		if r, ok := pk.(*packet.NetworkStackLatency); ok && r.NeedsResponse {
			b.send(&packet.NetworkStackLatency{Timestamp: r.Timestamp * 1_000_000, NeedsResponse: true})
		}
		v, ok := pk.(*packet.Text)
		return ok && strings.Contains(v.Message, "Current connection") && !strings.Contains(v.Message, "timed out")
	})
	b.send(&packet.SetPlayerGameType{GameType: packet.GameTypeCreative})
	b.until("operator game mode", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetPlayerGameType)
		return ok && v.GameType == packet.GameTypeCreative
	})
	b.command("deop @a")
	b.until("operator commands removed", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.AvailableCommands)
		return ok && !slices.Contains(v.EnumValues, "connectiontest")
	})
	b.command("execute at @p run worldborder center ~ ~")
	b.command("worldborder set 6")
	walls := map[int64]bool{}
	warned := false
	b.until("border warning and walls", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.PlayerFog:
			warned = slices.Contains(v.Stack, "minecraft:fog_crimson_forest")
		case *packet.AddActor:
			if v.EntityType == "minecraft:armor_stand" && v.EntityMetadata[p.EntityDataKeyHeight] == float32(25) {
				walls[v.EntityUniqueID] = true
			}
		}
		return warned && len(walls) == 4
	})
	b.command("worldborder set 59999968")
	b.until("warning and walls cleared", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.PlayerFog:
			warned = slices.Contains(v.Stack, "minecraft:fog_crimson_forest")
		case *packet.RemoveActor:
			delete(walls, v.EntityUniqueID)
		}
		return !warned && len(walls) == 0
	})
}

func TestMobTeam(t *testing.T) {
	b := start(t, false, nil)
	b.until("commands", func(pk packet.Packet) bool { _, ok := pk.(*packet.AvailableCommands); return ok })
	b.command(`execute at @p run summon cow ~ ~ ~1 {NoAI:1b}`)
	b.command(`execute at @p run summon cow ~ ~ ~2 {NoAI:1b,CustomName:"Daisy",CustomNameVisible:1b}`)
	var cow uint64
	known := make(map[uint64]p.EntityMetadata) // later packets only carry what changed
	waitName := func(what, want string, always byte) {
		b.until(what, func(pk packet.Packet) bool {
			var id uint64
			var m p.EntityMetadata
			switch v := pk.(type) {
			case *packet.AddActor:
				if v.EntityType != "minecraft:cow" {
					return false
				}
				id, m = v.EntityRuntimeID, v.EntityMetadata
				known[id] = m
			case *packet.SetActorData:
				if id, m = v.EntityRuntimeID, known[v.EntityRuntimeID]; m == nil {
					return false
				}
				maps.Copy(m, v.EntityMetadata)
			default:
				return false
			}
			if cow != 0 && cow != id || m[p.EntityDataKeyName] != want || m[p.EntityDataKeyAlwaysShowNameTag] != always {
				return false
			}
			cow = id
			return true
		})
	}
	waitName("cow name", "Daisy", 1)
	b.command("team add green")
	b.command("team modify green color green")
	b.command(`team modify green prefix "[G]"`)
	b.command("team join green @e[type=cow,name=Daisy,limit=1]")
	waitName("team prefix and colour", "§a[G]§r§aDaisy§r§a", 1)
	b.command("team modify green nametagVisibility never")
	waitName("hidden team name", "", 0)
	b.command("team remove green")
	waitName("restored cow name", "Daisy", 1)
}

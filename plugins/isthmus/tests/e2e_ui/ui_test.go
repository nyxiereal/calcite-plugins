//go:build linux

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/google/uuid"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (b *bot) form(label string) uint32 {
	var id uint32
	b.until(label, func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ModalFormRequest)
		if ok && strings.Contains(string(v.FormData), label) {
			id = v.FormID
			return true
		}
		return false
	})
	return id
}
func (b *bot) client(cmd string) {
	b.send(&packet.CommandRequest{CommandLine: cmd, CommandOrigin: p.CommandOrigin{UUID: uuid.New()}})
}
func (b *bot) title(msg string) {
	b.command(`title @a title {text:"%s",color:"red"}`, msg)
	b.until(msg, func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		return ok && v.ActionType == packet.TitleActionSetTitle && v.Text == "§c"+msg
	})
}
func (b *bot) row(value int32) {
	b.command("scoreboard players set Alpha points %d", value)
	b.until(fmt.Sprintf("sidebar %d", value), func(pk packet.Packet) bool {
		if v, ok := pk.(*packet.SetScore); ok {
			for _, row := range v.Entries {
				if row.Score == value && strings.Contains(row.DisplayName, "[A]") && strings.Contains(row.DisplayName, "Alpha") {
					return true
				}
			}
		}
		return false
	})
}
func TestUI(t *testing.T) {
	b := start(t, false, nil)
	b.until("commands", func(pk packet.Packet) bool {
		if v, ok := pk.(*packet.AvailableCommands); ok {
			server, local := false, false
			for _, cmd := range v.Commands {
				server = server || cmd.Name == "list"
				local = local || cmd.Name == "isthmus"
			}
			return server && local
		}
		return false
	})
	b.command(`tellraw @a {translate:"multiplayer.player.joined",with:["Guest"]}`)
	b.until("localized chat", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && v.NeedsTranslation && v.Message == "%multiplayer.player.joined" && len(v.Parameters) == 1 && v.Parameters[0] == "Guest"
	})
	b.title("Hello")
	b.command("title @a times 5 30 10")
	b.until("title timing", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		return ok && v.ActionType == packet.TitleActionSetDurations && v.FadeInDuration == 5 && v.RemainDuration == 30 && v.FadeOutDuration == 10
	})
	b.command(`title @a actionbar "Action"`)
	b.until("action bar", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		return ok && v.ActionType == packet.TitleActionSetActionBar && v.Text == "Action"
	})
	b.command(`title @a subtitle "Sub"`)
	b.until("subtitle", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetTitle)
		return ok && v.ActionType == packet.TitleActionSetSubtitle && v.Text == "Sub"
	})
	b.command(`bossbar add ui:test "Loading"`)
	b.command("bossbar set ui:test players @a")
	b.until("boss bar", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.BossEvent)
		return ok && v.EventType == packet.BossEventShow && v.BossBarTitle == "Loading"
	})
	b.command("scoreboard objectives add points dummy")
	b.command("scoreboard objectives setdisplay sidebar points")
	b.command("team add red")
	b.command(`team modify red prefix "[A]"`)
	b.command("team join red Alpha")
	b.row(9)
	b.command("scoreboard objectives add stats dummy")
	b.command("scoreboard objectives setdisplay list stats")
	b.command("scoreboard players set @a stats 77")
	b.until("list objective", func(pk packet.Packet) bool {
		if v, ok := pk.(*packet.SetScore); ok {
			for _, row := range v.Entries {
				if row.ObjectiveName == "list" && row.Score == 77 && row.EntityUniqueID == 1 {
					return true
				}
			}
		}
		return false
	})
	b.client("/isthmus ping")
	b.until("round trip request", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.NetworkStackLatency)
		if !ok || !v.NeedsResponse {
			return false
		}
		b.send(&packet.NetworkStackLatency{Timestamp: v.Timestamp * 1_000_000, NeedsResponse: true})
		return true
	})
	b.until("ping", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && strings.HasPrefix(v.Message, "Ping: ")
	})
	b.client("/isthmus players")
	b.form(".Viewer")

	b.client("/isthmus settings")
	id := b.form("Isthmus settings")
	b.send(&packet.ModalFormResponse{FormID: id, ResponseData: p.Option([]byte("[true,true,1]"))})
	b.until("coordinates", func(pk packet.Packet) bool {
		if v, ok := pk.(*packet.GameRulesChanged); ok {
			for _, r := range v.GameRules {
				if r.Name == "showcoordinates" && r.Value == true {
					return true
				}
			}
		}
		return false
	})
	b.client("/isthmus statistics")
	b.form("Statistics")
	b.command("advancement grant @a only minecraft:story/mine_stone")
	b.until("advancement toast", func(pk packet.Packet) bool { v, ok := pk.(*packet.ToastRequest); return ok && v.Message != "" })
	b.client("/isthmus advancements")
	b.form("Advancements")
	b.command(`dialog show @a {type:"minecraft:notice",title:"Welcome",body:{type:"minecraft:plain_message",contents:"Test dialog"},action:{label:"List players",action:{type:"minecraft:run_command",command:"/list"}}}`)
	dialog := b.form("Welcome")
	b.send(&packet.ModalFormResponse{FormID: dialog, ResponseData: p.Option([]byte("0"))})
	confirm := b.form("Run command?")
	b.send(&packet.ModalFormResponse{FormID: confirm, ResponseData: p.Option([]byte("true"))})
	b.until("confirmed command", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && strings.Contains(v.Message, "Viewer")
	})
	b.command("give @a minecraft:writable_book")
	b.until("writable book", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.InventorySlot)
		return ok && v.WindowID == 0 && v.Slot == 0 && v.NewItem.Stack.Count == 1
	})
	b.send(&packet.BookEdit{InventorySlot: 0, ActionType: packet.BookActionReplacePage, Text: "Hello page"})
	b.until("edited page", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.InventorySlot)
		return ok && strings.Contains(fmt.Sprint(v.NewItem.Stack.NBTData), "Hello page")
	})
	b.send(&packet.BookEdit{InventorySlot: 0, ActionType: packet.BookActionSign, Title: "My Book"})
	b.until("signed book", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.InventorySlot)
		return ok && v.NewItem.Stack.NBTData["title"] == "My Book"
	})
	b.client("/isthmus offhand")
	var book p.ItemInstance
	b.until("offhand", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.InventoryContent:
			if v.WindowID == p.WindowIDOffHand && len(v.Content) > 0 {
				book = v.Content[0]
			}
		case *packet.InventorySlot:
			if v.WindowID == p.WindowIDOffHand {
				book = v.NewItem
			}
		}
		return book.Stack.NBTData["title"] == "My Book"
	})
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickAir, Hand: 1, HeldItem: book, Position: b.GameData().PlayerPosition}})
	b.form("Hello page")
	b.command("item replace entity @a weapon.mainhand with minecraft:map")
	b.until("empty map", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.InventorySlot)
		if ok && v.WindowID == 0 && v.Slot == 0 {
			b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickAir, HeldItem: v.NewItem, Position: b.GameData().PlayerPosition}})
			return true
		}
		return false
	})
	var mapID int64
	b.until("map image", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ClientBoundMapItemData)
		if !ok {
			return false
		}
		mapID = v.MapID
		pixels, _ := v.Pixels.Value()
		return len(pixels) > 0
	})
	b.command("item replace entity @a weapon.mainhand with air")
	b.command("execute at @p run setblock ~ ~1 ~3 stone")
	b.command(`execute at @p run summon item_frame ~ ~1 ~2 {Facing:2b,Item:{id:"minecraft:filled_map",count:1,components:{"minecraft:map_id":%d}}}`, mapID)
	frame, image := false, false
	b.until("framed map", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.BlockActorData:
			item, _ := v.NBTData["Item"].(map[string]any)
			tag, _ := item["tag"].(map[string]any)
			if tag["map_uuid"] == mapID {
				frame = true
			}
		case *packet.ClientBoundMapItemData:
			pixels, _ := v.Pixels.Value()
			if v.MapID == mapID && len(pixels) == 128*128 {
				image = true
			}
		}
		return frame && image
	})
	b.send(&packet.MapInfoRequest{MapID: mapID})
	b.until("requested map", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ClientBoundMapItemData)
		if !ok {
			return false
		}
		pixels, _ := v.Pixels.Value()
		return v.MapID == mapID && len(pixels) == 128*128
	})
	b.command("execute at @p run worldborder center ~ ~")
	b.command("worldborder set 8")
	b.until("border particles", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.LevelEvent)
		return ok && v.EventType == packet.LevelEventParticleLegacyEvent|packet.ParticleTypeRisingBorderDust
	})
	b.command("worldborder set 59999968")
	b.command("save-all flush")
	b.wait("Saved the game")
	b.command("restart")
	line := b.wait(") is running")
	match := regexp.MustCompile(`The new process \(([0-9]+)\) is running`).FindStringSubmatch(line)
	if len(match) != 2 {
		t.Fatal("missing handoff pid")
	}
	pid, err := strconv.Atoi(match[1])
	b.check(err)
	b.client("/list")
	b.until("handoff command", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && strings.Contains(v.Message, "Viewer")
	})
	b.title("Handoff")
	b.row(10)
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	b.check(err)
	dir, err := os.Stat(b.dir)
	b.check(err)
	if pid <= 1 || pid == b.supervisor || !os.SameFile(cwd, dir) {
		t.Fatal("unexpected child")
	}
	b.check(syscall.Kill(pid, syscall.SIGKILL))
	b.until("crash recovery", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.PlayStatus)
		return ok && v.Status == packet.PlayStatusPlayerSpawn
	})
	b.title("Recovered")
	b.row(11)
}

func TestConduct(t *testing.T) {
	b := start(t, true, nil)
	id := b.form("Read the server rules")
	b.send(&packet.ModalFormResponse{FormID: id, ResponseData: p.Option([]byte("true"))})
	b.until("spawn after agreement", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.PlayStatus)
		return ok && v.Status == packet.PlayStatusPlayerSpawn
	})
	b.title("Agreed")
}

func TestTranslations(t *testing.T) {
	path := os.Getenv("ISTHMUS_EN_US")
	if path == "" {
		t.Skip("set ISTHMUS_EN_US to the extracted 26.4.1 en_us.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]string
	if err := json.Unmarshal(data, &en); err != nil {
		t.Fatal(err)
	}
	b := start(t, false, data)
	b.until("command tree", func(pk packet.Packet) bool { _, ok := pk.(*packet.AvailableCommands); return ok })
	b.command("gamemode creative @a")
	mode := strings.ReplaceAll(en["gameMode.changed"], "%s", en["gameMode.creative"])
	b.until("game mode", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.Text)
		return ok && !v.NeedsTranslation && strings.Contains(v.Message, mode)
	})
	b.command("advancement grant @a only minecraft:story/mine_diamond")
	b.until("advancement title", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ToastRequest)
		return ok && v.Message == en["advancements.story.mine_diamond.title"]
	})
	b.client("/isthmus advancements")
	choose := func(label string) {
		b.until("advancement "+label, func(pk packet.Packet) bool {
			v, ok := pk.(*packet.ModalFormRequest)
			if !ok {
				return false
			}
			var form struct{ Buttons []struct{ Text string } }
			b.check(json.Unmarshal(v.FormData, &form))
			for i, button := range form.Buttons {
				if strings.Contains(button.Text, label) {
					b.send(&packet.ModalFormResponse{FormID: v.FormID, ResponseData: p.Option([]byte(strconv.Itoa(i)))})
					return true
				}
			}
			t.Fatalf("no advancement %q in %s", label, v.FormData)
			return false
		})
	}
	choose(en["advancements.story.root.title"])
	choose(en["advancements.story.mine_diamond.title"])
	detail := b.form(en["advancements.story.mine_diamond.description"])
	b.send(&packet.ModalFormResponse{FormID: detail, CancelReason: p.Option(byte(packet.ModalFormCancelReasonUserClosed))})
	b.command(`title @a title {keybind:"key.jump"}`)
	b.until("keybind", func(pk packet.Packet) bool { v, ok := pk.(*packet.SetTitle); return ok && v.Text == en["key.jump"] })
	b.command(`bossbar add ui:cat {translate:"entity.minecraft.cat"}`)
	b.command("bossbar set ui:cat players @a")
	b.until("entity name", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.BossEvent)
		return ok && v.BossBarTitle == en["entity.minecraft.cat"]
	})
	b.command(`scoreboard objectives add points dummy {translate:"item.minecraft.diamond"}`)
	b.command("scoreboard objectives setdisplay sidebar points")
	b.command("scoreboard players set Alpha points 5")
	b.until("scoreboard title", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.SetDisplayObjective)
		return ok && v.DisplayName == en["item.minecraft.diamond"]
	})
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	pos := p.BlockPos{12, -60, 2}
	b.command(`setblock 12 -60 2 chest{CustomName:{translate:"item.minecraft.apple"}}`)
	b.until("chest", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateBlock)
		return ok && v.Position == pos && v.Layer == 0
	})
	b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: pos, BlockFace: 2, ClickedPosition: [3]float32{.5, .5, 0}}})
	named := false
	b.until("translated chest title", func(pk packet.Packet) bool {
		switch v := pk.(type) {
		case *packet.BlockActorData:
			if v.Position == pos && v.NBTData["CustomName"] == en["item.minecraft.apple"] {
				named = true
			}
		case *packet.ContainerOpen:
			if !named {
				t.Fatal("missing translated title before open")
			}
			b.send(&packet.ContainerClose{WindowID: v.WindowID, ContainerType: v.ContainerType})
			return true
		}
		return false
	})
	b.command(`give @a minecraft:stone[minecraft:custom_name={translate:"item.minecraft.apple"}]`)
	b.until("item name", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.InventorySlot)
		if !ok {
			return false
		}
		display, _ := v.NewItem.Stack.NBTData["display"].(map[string]any)
		return display["Name"] == en["item.minecraft.apple"]
	})
	b.command(`execute at @p run summon text_display ~ ~1 ~2 {text:{translate:"item.minecraft.diamond"}}`)
	var display uint64
	displayText := func(want string) func(packet.Packet) bool {
		return func(pk packet.Packet) bool {
			if v, ok := pk.(*packet.PrimitiveShapes); ok {
				for _, shape := range v.Shapes {
					if label, ok := shape.ExtraShapeData.(*p.TextShape); ok && label.Text == want && (display == 0 || shape.NetworkID == display) {
						display = shape.NetworkID
						return true
					}
				}
			}
			return false
		}
	}
	b.until("text display", displayText(en["item.minecraft.diamond"]))
	b.command(`data merge entity @e[type=minecraft:text_display,limit=1] {text:{translate:"item.minecraft.apple"}}`)
	b.until("updated text display", displayText(en["item.minecraft.apple"]))
	b.command(`execute at @p run summon mannequin ~ ~ ~3 {CustomName:{translate:"item.minecraft.apple"},description:{translate:"entity.minecraft.cat"}}`)
	b.until("mannequin name and description", func(pk packet.Packet) bool {
		var m p.EntityMetadata
		switch v := pk.(type) {
		case *packet.AddPlayer:
			m = v.EntityMetadata
		case *packet.SetActorData:
			m = v.EntityMetadata
		}
		return m[p.EntityDataKeyName] == en["item.minecraft.apple"] && m[p.EntityDataKeyScore] == en["entity.minecraft.cat"]
	})
	b.command("kill @a")
	b.until("translated death", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.DeathInfo)
		if !ok {
			return false
		}
		if !strings.Contains(v.Cause, "Viewer") || strings.Contains(v.Cause, "death.") || strings.Contains(v.Cause, "%s") {
			t.Fatalf("untranslated death %q", v.Cause)
		}
		return true
	})
}

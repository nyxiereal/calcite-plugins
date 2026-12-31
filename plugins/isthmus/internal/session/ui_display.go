package session

import (
	"strings"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func init() {
	register(func(s *session) {
		bars := bossBars{session: s, next: 1 << 48, bars: make(map[uuid.UUID]packet.BossEvent)}
		on(s, bars.update)
		on(s, func(spawned) {
			for _, bar := range bars.bars {
				bars.show(bar)
			}
		})
		on(s, func(worldReset) {
			for _, bar := range bars.bars {
				bars.hide(bar)
			}
		})
		on(s, func(java.Reconfiguring) { clear(bars.bars) })
		on(s, func(e java.Title) {
			if p := s.titlePacket(e); p != nil {
				s.send(p)
			}
		})
	})
}

func (s *session) titlePacket(e java.Title) *packet.SetTitle {
	t := &packet.SetTitle{Text: s.language.Plain(e.Text)}
	switch e.Action {
	case "title":
		t.ActionType = packet.TitleActionSetTitle
	case "subtitle":
		t.ActionType = packet.TitleActionSetSubtitle
	case "actionbar":
		t.ActionType = packet.TitleActionSetActionBar
	case "times":
		t.ActionType = packet.TitleActionSetDurations
		t.FadeInDuration = e.FadeIn
		t.RemainDuration = e.Stay
		t.FadeOutDuration = e.FadeOut
	case "clear":
		t.ActionType = packet.TitleActionClear
	case "reset":
		t.ActionType = packet.TitleActionReset
	default:
		return nil
	}
	return t
}

type bossBars struct {
	*session
	next int64
	bars map[uuid.UUID]packet.BossEvent
}

func (b *bossBars) update(e java.BossBar) {
	bar, exists := b.bars[e.ID]
	if !exists {
		if e.Action != 0 || len(b.bars) >= 16 {
			return
		}
		b.next++
		bar.BossEntityUniqueID = b.next
	}
	if e.Action == 1 {
		if b.ready {
			b.hide(bar)
		}
		delete(b.bars, e.ID)
		return
	}
	if e.Action == 0 || e.Action == 3 {
		bar.BossBarTitle = text.Clip(strings.ReplaceAll(b.language.Plain(e.Title), "%", "%%%%"), 256)
	}
	if e.Action == 0 || e.Action == 2 {
		bar.HealthPercentage = max(0, min(1, e.Health))
	}
	if e.Action == 0 || e.Action == 4 {
		bar.Colour = byte(e.Color)
		if e.Color == 6 {
			bar.Colour = packet.BossEventColourWhite
		}
		bar.Overlay = byte(e.Overlay)
	}
	old := b.bars[e.ID]
	b.bars[e.ID] = bar
	if !b.ready || bar == old {
		return
	}
	if !exists {
		b.show(bar)
		return
	}
	switch e.Action {
	case 0:
		b.hide(old)
		b.show(bar)
		return
	case 2:
		bar.EventType = packet.BossEventHealthPercentage
	case 3:
		bar.EventType = packet.BossEventTitle
	case 4:
		bar.EventType = packet.BossEventTexture
	default:
		return
	}
	b.send(&bar)
}

func (b *bossBars) show(bar packet.BossEvent) {
	// Bedrock drops bars without an actor. Reserve IDs above the Java entity range.
	pos := vector(b.pos.Pos)
	pos[1] -= 16
	meta := protocol.NewEntityMetadata()
	meta.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagInvisible)
	meta[protocol.EntityDataKeyScale] = float32(0)
	b.send(&packet.AddActor{EntityUniqueID: bar.BossEntityUniqueID, EntityRuntimeID: uint64(bar.BossEntityUniqueID), EntityType: "minecraft:armor_stand", Position: pos, EntityMetadata: meta}, &bar)
}
func (b *bossBars) hide(bar packet.BossEvent) {
	bar.EventType = packet.BossEventHide
	b.send(&bar, &packet.RemoveActor{EntityUniqueID: bar.BossEntityUniqueID})
}

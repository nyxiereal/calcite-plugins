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
		bars := bossBars{session: s, initialised: s.spawned, next: 1 << 48, bars: make(map[uuid.UUID]packet.BossEvent)}
		on(s, bars.update)
		show := func() {
			if bars.initialised && s.ready && !s.playerState.dimension {
				for _, bar := range bars.bars {
					bars.show(bar)
				}
			}
		}
		on(s, func(pk *packet.SetLocalPlayerAsInitialised) {
			if pk.EntityRuntimeID == self && !bars.initialised {
				bars.initialised = true
				show()
			}
		})
		on(s, func(spawned) { show() })
		on(s, func(dimensionReady) { show() })
		on(s, func(worldReset) {
			for _, bar := range bars.bars {
				bars.hide(bar)
			}
		})
		on(s, func(java.Reconfiguring) { clear(bars.bars) })
	})
}

func defaultTitleTimes() packet.SetTitle {
	return packet.SetTitle{ActionType: packet.TitleActionSetDurations, FadeInDuration: 10, RemainDuration: 70, FadeOutDuration: 20}
}

func (u *ui) serverTitle(e java.Title) {
	pk := u.titlePacket(e)
	if pk == nil {
		return
	}
	// Clear the indicator and restore the old timings before forwarding the server packet.
	u.hideIndicator()
	c := &u.charge
	switch e.Action {
	case "times":
		if pk.FadeInDuration < 0 {
			pk.FadeInDuration = c.times.FadeInDuration
		}
		if pk.RemainDuration < 0 {
			pk.RemainDuration = c.times.RemainDuration
		}
		if pk.FadeOutDuration < 0 {
			pk.FadeOutDuration = c.times.FadeOutDuration
		}
		c.times = *pk
		if c.titleTicks > 0 {
			c.titleTicks = c.titleDuration()
		}
	case "title":
		c.titleTicks = c.titleDuration()
	case "subtitle":
		if c.titleTicks == 0 {
			c.titleTicks = c.titleDuration()
		}
	case "actionbar":
		// Action bars use a fixed three seconds, independent of title times.
		c.actionBarTicks = 60
		if pk.Text == "" {
			c.actionBarTicks = 0
		}
	case "clear", "reset":
		c.titleTicks = 0
		if e.Action == "reset" {
			c.times = defaultTitleTimes()
		}
	}
	u.send(pk)
}

func (c *attackIndicator) titleDuration() int64 {
	return int64(c.times.FadeInDuration) + int64(c.times.RemainDuration) + int64(c.times.FadeOutDuration)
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
	initialised bool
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
		if b.initialised && b.ready && !b.playerState.dimension {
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
	if !b.initialised || !b.ready || b.playerState.dimension || bar == old {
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

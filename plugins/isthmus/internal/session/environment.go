package session

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func init() { register(installEnvironment) }

func installEnvironment(s *session) {
	rule := func(name string, v bool) {
		s.send(&packet.GameRulesChanged{GameRules: []protocol.GameRule{{Name: name, Value: v}}})
	}
	on(s, func(worldStarted) { rule("doimmediaterespawn", s.joined.ImmediateRespawn) })
	on(s, func(e java.GameEvent) {
		if e.ID == 11 {
			s.joined.ImmediateRespawn = e.Param == 1
			rule("doimmediaterespawn", s.joined.ImmediateRespawn)
		}
	})
	var rain, thunder float32
	weather := func(e java.Weather) {
		if e.Rain != rain {
			id := int32(packet.LevelEventStopRaining)
			if e.Rain > 0 {
				id = packet.LevelEventStartRaining
			}
			s.send(&packet.LevelEvent{EventType: id, EventData: int32(e.Rain * 65535)})
			rain = e.Rain
		}
		// Bedrock starts rain on its own if it receives thunder under a clear sky.
		if rain == 0 {
			e.Thunder = 0
		}
		if e.Thunder != thunder {
			id := int32(packet.LevelEventStopThunderstorm)
			if e.Thunder > 0 {
				id = packet.LevelEventStartThunderstorm
			}
			s.send(&packet.LevelEvent{EventType: id, EventData: int32(e.Thunder * 65535)})
			thunder = e.Thunder
		}
	}
	on(s, weather)
	on(s, func(worldReset) { weather(java.Weather{}) })

	var day dayClock
	speed := float64(20)
	var frozen, manual, timeDirty bool
	var steps int32
	clockMode := func() {
		sync := frozen || speed != 20 || day.known && day.rate != 1
		if sync != manual {
			manual = sync
			rule("dodaylightcycle", !manual)
		}
	}
	on(s, func(java.Joined) { day = dayClock{}; speed, frozen, steps, timeDirty = 20, false, 0, false })
	on(s, func(e java.Time) {
		now := day.update(e)
		clockMode()
		if s.backlogged() {
			timeDirty = true
			return
		}
		timeDirty = false
		s.send(&packet.SetTime{Time: now})
	})
	on(s, func(e java.TickingState) {
		speed, frozen, steps = float64(min(10000, max(1, e.Rate))), e.Frozen, 0
		clockMode()
	})
	on(s, func(e java.TickingStep) { steps = max(0, e.Steps) })
	on(s, func(tick) {
		if timeDirty && !s.backlogged() {
			timeDirty = false
			s.send(&packet.SetTime{Time: day.time()})
		}
		if !manual || !day.known || day.rate == 0 {
			return
		}
		delta := speed / 20
		if frozen {
			if steps == 0 {
				return
			}
			steps--
			delta = 1
		}
		last := day.time()
		day.current += day.rate * delta
		if now := day.time(); now != last {
			if s.backlogged() {
				timeDirty = true
				return
			}
			timeDirty = false
			s.send(&packet.SetTime{Time: now})
		}
	})
}

// Java can omit the clock from a time packet when only the world age changed.
type dayClock struct {
	age                  int64
	start, current, rate float64
	known                bool
}

const moonCycle = 24000 * 8

func (c *dayClock) time() int32 {
	v := int32(math.Mod(math.Floor(c.current), moonCycle))
	if v < 0 {
		v += moonCycle
	}
	return v
}

func (c *dayClock) update(e java.Time) int32 {
	for i, clock := range e.Clocks {
		if clock.Name == "minecraft:overworld" || clock.Name == "" && i == 0 {
			c.age, c.known = e.GameTime, true
			c.start = float64(clock.Ticks%moonCycle) + float64(clock.Partial)
			c.rate = float64(clock.Rate)
			break
		}
	}
	if c.known {
		c.current = c.start + float64(e.GameTime-c.age)*c.rate
	} else {
		c.current = float64(e.GameTime % moonCycle)
	}
	return c.time()
}

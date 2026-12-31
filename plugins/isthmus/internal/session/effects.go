package session

import (
	"math/rand/v2"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (a *actors) position(id int32) (mgl32.Vec3, bool) {
	if id == a.joined.EntityID {
		return vector(a.pos.Pos), true
	}
	if v := a.all[id]; v != nil {
		return v.motion.Position, true
	}
	return mgl32.Vec3{}, false
}

func (a *actors) fx() effects.Context {
	return effects.Context{Dimension: byte(a.terrain.dimension), Block: world.NetworkID, Position: a.position,
		Item: func(stack items.Stack) p.ItemStack { v, _ := a.itemContext().Bedrock(stack, 1); return v.Stack }}
}

func (a *actors) installEffects() {
	s := a.session
	on(s, func(e java.Sound) {
		if !s.ready {
			return
		}
		sound, ok := effects.LookupSound(e.ID, e.Name)
		if !ok {
			return
		}
		pos := vector(e.Pos)
		if e.EntityID != -1 {
			pos, ok = a.position(e.EntityID)
			if !ok {
				return
			}
		}
		pk := sound.Play(pos, e.Volume, e.Pitch)
		if pk == nil {
			return
		}
		if e.EntityID != -1 {
			if v := a.all[e.EntityID]; v != nil && v.visible {
				pk.AttachOptions = p.Option(p.SoundAttachOptions{EntityRuntimeID: v.Runtime})
			}
		}
		s.send(pk)
	})
	on(s, func(e java.StopSound) {
		if e.Name == "" {
			if e.Source < 0 {
				s.send(&packet.StopSound{StopAll: true})
			}
			return
		}
		if sound, ok := effects.LookupSound(-1, e.Name); ok && sound.Bedrock != "" {
			s.send(&packet.StopSound{SoundName: sound.Bedrock})
		}
	})
	on(s, func(e java.LevelEvent) {
		if !s.ready {
			return
		}
		c := a.fx()
		if e.ID == 1010 {
			names := s.joined.Registries.Names["minecraft:jukebox_song"]
			if e.Data < 0 || int(e.Data) >= len(names) || len(names[e.Data]) > 128 {
				return
			}
			c.Jukebox = []string{"music_disc." + strings.TrimPrefix(names[e.Data], "minecraft:")}
			e.Data = 0
		}
		pos := mgl32.Vec3{float32(e.Pos.X) + .5, float32(e.Pos.Y) + .5, float32(e.Pos.Z) + .5}
		s.send(c.Level(e.ID, e.Data, pos, e.Global)...)
	})
	on(s, func(e java.Particles) {
		if !s.ready {
			return
		}
		fx, n, err := effects.DecodeParticle(e.Data)
		if err != nil || n != len(e.Data) {
			return
		}
		c := a.fx()
		for range min(max(1, e.Count), 32) {
			if !a.particles.Allow() {
				break
			}
			pos := vector(e.Pos)
			if e.Count > 0 {
				for i, d := range vector(e.Dist) {
					pos[i] += float32(rand.NormFloat64()) * d
				}
			}
			if pk := c.Particle(fx, pos); pk != nil {
				s.send(pk)
			}
		}
	})
	on(s, func(e java.Explosion) {
		if !s.ready {
			return
		}
		fx := effects.Particle{ID: -1}
		if v, n, err := effects.DecodeParticle(e.Particle); err == nil && n == len(e.Particle) {
			fx = v
		}
		var sound effects.Sound
		if e.Sound != nil {
			sound, _ = effects.LookupSound(e.Sound.ID, e.Sound.Name)
		}
		s.send(a.fx().Explosion(vector(e.Pos), e.Radius, fx, sound)...)
	})
}

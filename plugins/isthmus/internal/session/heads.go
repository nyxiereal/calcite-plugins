package session

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/heads"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type standHead struct {
	actor   *actor
	texture heads.Texture
}

type headSkin struct {
	ID   uuid.UUID
	Skin protocol.Skin
}

type skullProfile struct {
	owner   uuid.UUID
	pos     model.BlockPos
	texture string
}

func (s *session) headTexture(property string, owner uuid.UUID) heads.Texture {
	if property == "" && owner != uuid.Nil && s.skins != nil && !s.config.Unverified {
		return heads.Texture{Pixels: s.skins.Head(owner)}
	}
	return heads.Texture{Property: property}
}

func (s *session) helmetTexture(stack items.Stack) heads.Texture {
	property, owner := items.HeadProfile(stack)
	return s.headTexture(property, owner)
}

func init() {
	register(func(s *session) {
		if s.skins == nil || s.config.Unverified {
			return
		}
		m := heads.New(s.ctx, s.skins, func(pk packet.Packet) {
			if update, ok := pk.(*packet.PlayerSkin); ok {
				s.dispatch(wornSkin{update.UUID, update.Skin})
				return
			}
			s.send(pk)
		})
		on(s, func(p skullProfile) { m.Place(p.pos, s.headTexture(p.texture, p.owner)) })
		on(s, func(java.Chunk) { m.Refresh() })
		on(s, func(java.ViewCenter) { m.Refresh() })
		on(s, func(java.ViewDistance) { m.Refresh() })
		on(s, func(e java.Unload) { m.Unload(e.Pos) })
		on(s, func(e java.Blocks) {
			for _, c := range e.Changes {
				switch world.Info(c.State).Name {
				case "minecraft:player_head", "minecraft:player_wall_head":
					m.Refresh()
				default:
					m.Remove(c.Pos)
				}
			}
		})

		selfID := s.bed.Identity.UUID
		s.skins.RememberHead(selfID, s.bed.ClientData.Skin)
		base := map[uuid.UUID]protocol.Skin{selfID: s.bed.ClientData.Skin}
		players := make(map[int32]uuid.UUID)
		textures := make(map[uuid.UUID]heads.Texture)
		equip := func(id uuid.UUID, texture heads.Texture) {
			if texture == (heads.Texture{}) {
				delete(textures, id)
			} else {
				textures[id] = texture
			}
			if look, ok := base[id]; ok {
				m.Wear(id, look, texture)
			}
		}
		on(s, func(e headSkin) {
			base[e.ID] = e.Skin
			if texture, ok := textures[e.ID]; ok {
				// The player list can replace a composed appearance even if the skin ID stayed the same.
				m.Forget(e.ID)
				m.Wear(e.ID, e.Skin, texture)
			}
		})
		on(s, func(e standHead) {
			v := e.actor
			m.Stand(v.Java, e.texture, func() heads.Pose {
				pitch, yaw, scale := v.state.StandHead()
				origin := v.motion.Position
				origin[1] += 1.4375 * scale
				return heads.Pose{Position: origin, Yaw: v.motion.Yaw + yaw, Pitch: pitch, Scale: 1.16 * scale}
			})
		})
		on(s, func(e java.EntitySpawn) { m.Stand(e.EntityID, heads.Texture{}, nil) })
		on(s, func(e java.PlayerSpawn) { players[e.EntityID] = e.UUID })
		on(s, func(e java.Equipment) {
			id, ok := players[e.EntityID]
			if !ok || id == selfID {
				return
			}
			for _, v := range e.Slots {
				if v.Slot == byte(entity.Head) {
					equip(id, s.helmetTexture(v.Stack))
				}
			}
		})
		on(s, func(e java.EntityRemove) {
			m.Stand(e.EntityID, heads.Texture{}, nil)
			if id, ok := players[e.EntityID]; ok {
				delete(players, e.EntityID)
				delete(textures, id)
				m.Forget(id)
			}
		})
		on(s, func(e java.PlayerRemove) {
			if e.UUID != selfID {
				delete(base, e.UUID)
				delete(textures, e.UUID)
				m.Forget(e.UUID)
			}
		})
		var helmet items.Stack
		on(s, func(tick) {
			if current := s.helmet(); !equalStack(helmet, current) {
				helmet = current
				equip(selfID, s.helmetTexture(current))
			}
			if !s.backlogged() {
				m.Tick(s.pos.Pos, s.block)
			}
		})
		on(s, func(r worldReset) {
			equip(selfID, heads.Texture{})
			m.Reset(r.KeepTerrain)
			clear(players)
			clear(textures)
			helmet = items.Stack{}
		})
		on(s, func(java.Reconfiguring) {
			look := base[selfID]
			clear(base)
			base[selfID] = look
		})
	})
}

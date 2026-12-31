package heads

import (
	"cmp"
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	maxHeads    = 128
	distance    = 32
	maxTracked  = 4096
	maxTextures = 4 << 20
)

type Cache interface {
	Request(context.Context, string) <-chan protocol.Skin
}

// Texture uses a Java property when present. Pixels holds the two Bedrock head layers.
type Texture struct {
	Property string
	Pixels   string
}

func (t Texture) size() int { return len(t.Property) + len(t.Pixels) }

func (m *Manager) request(t Texture) <-chan protocol.Skin {
	if t.Property != "" || len(t.Pixels) != 64*16*4 {
		return m.cache.Request(m.ctx, t.Property)
	}
	ch := make(chan protocol.Skin, 1)
	ch <- protocol.Skin{SkinData: []byte(t.Pixels), Trusted: protocol.Option(false)}
	return ch
}

type placed struct {
	pos     model.BlockPos
	texture Texture
	state   uint32
	dist    float64
	runtime uint64
	pending <-chan protocol.Skin
}

type worn struct {
	base    protocol.Skin
	texture Texture
	pending <-chan protocol.Skin
}

// Manager belongs to one session. Only the skin cache runs outside its event loop.
type Manager struct {
	ctx    context.Context
	cache  Cache
	send   func(packet.Packet)
	placed map[model.BlockPos]*placed
	worn   map[uuid.UUID]worn
	nearby []*placed
	next   uint64
	bytes  int
	dirty  bool
	last   model.Vec3
}

func New(ctx context.Context, cache Cache, send func(packet.Packet)) *Manager {
	return &Manager{ctx: ctx, cache: cache, send: send, next: 1 << 52, placed: make(map[model.BlockPos]*placed), worn: make(map[uuid.UUID]worn)}
}

// Place records the profile while the column is still being encoded. The state
// is available through the session's block lookup on the next tick.
func (m *Manager) Place(pos model.BlockPos, texture Texture) {
	m.dirty = true
	if old := m.placed[pos]; old != nil && old.texture == texture {
		return
	}
	m.Remove(pos)
	if texture.size() == 0 || texture.size() > 16<<10 || len(m.placed) >= maxTracked || m.bytes+texture.size() > maxTextures {
		return
	}
	m.placed[pos] = &placed{pos: pos, texture: texture}
	m.bytes += texture.size()
}

func (m *Manager) hide(h *placed) {
	if h.runtime != 0 {
		m.send(&packet.RemoveActor{EntityUniqueID: int64(h.runtime)})
		h.runtime = 0
	}
	h.pending = nil
}

func (m *Manager) Remove(pos model.BlockPos) {
	if h := m.placed[pos]; h != nil {
		m.hide(h)
		m.bytes -= h.texture.size()
		delete(m.placed, pos)
		m.dirty = true
	}
}

func (m *Manager) Unload(pos model.ChunkPos) {
	for p := range m.placed {
		if p.X>>4 == pos.X && p.Z>>4 == pos.Z {
			m.Remove(p)
		}
	}
}

// Refresh schedules a check after a column replacement or a state-only change.
func (m *Manager) Refresh() { m.dirty = true }

func (m *Manager) Reset(keepTerrain bool) {
	for pos, h := range m.placed {
		if keepTerrain {
			m.hide(h)
		} else {
			m.Remove(pos)
		}
	}
	clear(m.worn)
	clear(m.nearby)
	m.nearby = m.nearby[:0]
	m.dirty = true
}

func (m *Manager) selectHeads(feet model.Vec3, block func(model.BlockPos) (uint32, bool)) {
	clear(m.nearby)
	m.nearby = m.nearby[:0]
	for p, h := range m.placed {
		if m.dirty {
			state, ok := block(p)
			name := world.Info(state).Name
			if !ok || name != "minecraft:player_head" && name != "minecraft:player_wall_head" {
				m.Remove(p)
				continue
			}
			if state != h.state {
				m.hide(h)
				h.state = state
			}
		}
		x, y, z := float64(p.X)+.5-feet.X, float64(p.Y)+.5-feet.Y, float64(p.Z)+.5-feet.Z
		h.dist = x*x + y*y + z*z
		if h.dist > distance*distance {
			m.hide(h)
			continue
		}
		m.nearby = append(m.nearby, h)
	}
	slices.SortFunc(m.nearby, func(a, b *placed) int {
		return cmp.Or(cmp.Compare(a.dist, b.dist), cmp.Compare(a.pos.X, b.pos.X), cmp.Compare(a.pos.Y, b.pos.Y), cmp.Compare(a.pos.Z, b.pos.Z))
	})
	if len(m.nearby) > maxHeads {
		for _, h := range m.nearby[maxHeads:] {
			m.hide(h)
		}
		clear(m.nearby[maxHeads:])
		m.nearby = m.nearby[:maxHeads]
	}
	m.last, m.dirty = feet, false
}

// Tick caps work at eight in-flight placed heads and four spawns per tick.
func (m *Manager) Tick(feet model.Vec3, block func(model.BlockPos) (uint32, bool)) {
	budget := 4
	for id, w := range m.worn {
		select {
		case head := <-w.pending:
			m.send(&packet.PlayerSkin{UUID: id, Skin: wear(w.base, head)})
			w.pending = nil
			m.worn[id] = w
			budget--
			if budget == 0 {
				return
			}
		default:
		}
	}
	if m.dirty || feet != m.last {
		m.selectHeads(feet, block)
	}
	available := 8
	for _, h := range m.nearby {
		if h.pending != nil {
			available--
		}
	}
	for _, h := range m.nearby {
		if h.runtime != 0 {
			continue
		}
		if h.pending == nil {
			if available == 0 {
				continue
			}
			h.pending = m.request(h.texture)
			available--
		}
		select {
		case head := <-h.pending:
			h.pending = nil
			m.next++
			h.runtime = m.next
			m.spawn(h, head)
			budget--
			if budget == 0 {
				return
			}
		default:
		}
	}
}

// Wear restores the base skin when the helmet slot is empty. Dropping the
// previous channel also prevents a late texture from replacing a newer one.
func (m *Manager) Wear(id uuid.UUID, base protocol.Skin, texture Texture) {
	old, ok := m.worn[id]
	if texture.size() == 0 || texture.size() > 16<<10 {
		if ok {
			m.send(&packet.PlayerSkin{UUID: id, Skin: base})
			m.Forget(id)
		}
		return
	}
	if ok && old.texture == texture && old.base.SkinID == base.SkinID {
		return
	}
	if !ok && len(m.worn) >= maxHeads {
		return
	}
	m.worn[id] = worn{base: base, texture: texture, pending: m.request(texture)}
}

func (m *Manager) Forget(id uuid.UUID) { delete(m.worn, id) }

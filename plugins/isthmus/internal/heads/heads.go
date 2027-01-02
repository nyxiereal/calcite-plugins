package heads

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/go-gl/mathgl/mgl32"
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

type Pose struct {
	Position          mgl32.Vec3
	Yaw, Pitch, Scale float32
}

// The client shows a whole default body until it has processed a skin, so keep the helper hidden that long.
const loading = 5 * time.Second

type placed struct {
	revealAt time.Time
	failed   bool
	stand    func() Pose
	pose     Pose
	pos      model.BlockPos
	texture  Texture
	state    uint32
	dist     float64
	runtime  uint64
	pending  <-chan protocol.Skin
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
	stands map[int32]*placed
	worn   map[uuid.UUID]worn
	nearby []*placed
	next   uint64
	bytes  int
	dirty  bool
	last   model.Vec3
}

func New(ctx context.Context, cache Cache, send func(packet.Packet)) *Manager {
	return &Manager{ctx: ctx, cache: cache, send: send, next: 1 << 52, placed: make(map[model.BlockPos]*placed), stands: make(map[int32]*placed), worn: make(map[uuid.UUID]worn)}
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

// Stand tracks an equipped skull. Movement uses the latest entity pose when
// the texture arrives, even if the stand moved during the fetch.
func (m *Manager) Stand(id int32, texture Texture, pose func() Pose) {
	if h := m.stands[id]; h != nil {
		if h.texture == texture && pose != nil {
			h.stand = pose
			return
		}
		m.hide(h)
		delete(m.stands, id)
		m.bytes -= h.texture.size()
		m.dirty = true
	}
	if pose == nil || texture.size() == 0 || texture.size() > 16<<10 || len(m.stands) >= maxHeads || m.bytes+texture.size() > maxTextures {
		return
	}
	m.stands[id] = &placed{stand: pose, texture: texture}
	m.bytes += texture.size()
	m.dirty = true
}

func (m *Manager) hide(h *placed) {
	if h.runtime != 0 {
		m.send(&packet.RemoveActor{EntityUniqueID: int64(h.runtime)})
		h.runtime = 0
		h.revealAt = time.Time{}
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
	for id := range m.stands {
		m.Stand(id, Texture{}, nil)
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
	for _, h := range m.stands {
		next := h.stand()
		x, y, z := float64(next.Position[0])-feet.X, float64(next.Position[1])-feet.Y, float64(next.Position[2])-feet.Z
		h.dist = x*x + y*y + z*z
		if h.dist > distance*distance || next.Scale <= 0 {
			m.hide(h)
			continue
		}
		if h.pose.Scale != next.Scale {
			m.hide(h)
		}
		if h.runtime != 0 && h.pose != next {
			eye := next.Position
			eye[1] += 1.62
			m.send(&packet.MovePlayer{EntityRuntimeID: h.runtime, Position: eye, Yaw: next.Yaw, HeadYaw: next.Yaw, Pitch: next.Pitch, OnGround: true})
		}
		h.pose = next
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

func movedEnough(a, b model.Vec3) bool {
	dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return dx*dx+dy*dy+dz*dz >= 1
}

// updateStands moves visible armor-stand heads without rescanning or sorting all placed heads.
// It returns true when a stand enters or leaves range or changes scale and needs a full pass.
func (m *Manager) updateStands(feet model.Vec3) bool {
	for _, h := range m.stands {
		next := h.stand()
		x, y, z := float64(next.Position[0])-feet.X, float64(next.Position[1])-feet.Y, float64(next.Position[2])-feet.Z
		dist := x*x + y*y + z*z
		inRange := dist <= distance*distance && next.Scale > 0
		if h.runtime == 0 {
			if inRange && h.pending == nil && !h.failed {
				return true
			}
			continue
		}
		if !inRange || h.pose.Scale != next.Scale {
			return true
		}
		if h.pose != next {
			eye := next.Position
			eye[1] += 1.62
			m.send(&packet.MovePlayer{EntityRuntimeID: h.runtime, Position: eye, Yaw: next.Yaw, HeadYaw: next.Yaw, Pitch: next.Pitch, OnGround: true})
			h.pose = next
		}
	}
	return false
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
	if m.dirty || movedEnough(feet, m.last) || len(m.stands) > 0 && m.updateStands(feet) {
		m.selectHeads(feet, block)
	}
	now := time.Now()
	for _, h := range m.nearby {
		if h.runtime != 0 && !h.revealAt.IsZero() && now.After(h.revealAt) {
			h.revealAt = time.Time{}
			m.send(&packet.SetActorData{EntityRuntimeID: h.runtime, EntityMetadata: metadata(h)})
		}
	}
	available := 8
	for _, h := range m.nearby {
		if h.pending != nil {
			available--
		}
	}
	for _, h := range m.nearby {
		if h.runtime != 0 || h.failed {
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
	if base.PersonaSkin || texture.size() == 0 || texture.size() > 16<<10 {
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

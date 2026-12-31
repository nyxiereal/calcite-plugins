package session

import (
	"image"
	"image/color"
	"slices"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

// Java map colour IDs use the low two bits for brightness.
var mapRGB = [...]uint32{
	0, 0x7fb238, 0xf7e9a3, 0xc7c7c7, 0xff0000, 0xa0a0ff, 0xa7a7a7, 0x007c00,
	0xffffff, 0xa4a8b8, 0x976d4d, 0x707070, 0x4040ff, 0x8f7748, 0xfffcf5, 0xd87f33,
	0xb24cd8, 0x6699d8, 0xe5e533, 0x7fcc19, 0xf27fa5, 0x4c4c4c, 0x999999, 0x4c7f99,
	0x7f3fb2, 0x334cb2, 0x664c33, 0x667f33, 0x993333, 0x191919, 0xfaee4d, 0x5cdbd5,
	0x4a80ff, 0x00d93a, 0x815631, 0x700200, 0xd1b1a1, 0x9f5224, 0x95576c, 0x706c8a,
	0xba8524, 0x677535, 0xa04d4e, 0x392923, 0x876b62, 0x575c5c, 0x7a4958, 0x4c3e5c,
	0x4c3223, 0x4c522a, 0x8e3c2e, 0x251610, 0xbd3031, 0x943f61, 0x5c191d, 0x167e86,
	0x3a8e8c, 0x562c3e, 0x14b485, 0x646464, 0xd8af93, 0x7fa796,
}

func mapPixel(id byte) color.RGBA {
	i := id >> 2
	if i == 0 || int(i) >= len(mapRGB) {
		return color.RGBA{}
	}
	shade := [...]uint32{180, 220, 255, 135}[id&3]
	channel := func(n uint) byte { return byte((mapRGB[i] >> n & 255) * shade / 255) }
	// gophertunnel writes these pixels blue first, while the client reads red first.
	return color.RGBA{R: channel(0), G: channel(8), B: channel(16), A: 255}
}

func decoration(icon java.MapIcon, lang text.Language) (p.MapDecoration, bool) {
	kinds := [...]byte{0, 1, 2, 3, 4, 5, 6, 13, 14, 15, 26: 5, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 28, 27, 29}
	if icon.Type < 0 || int(icon.Type) >= len(kinds) {
		return p.MapDecoration{}, false
	}
	d := p.MapDecoration{Type: kinds[icon.Type], X: byte(icon.X), Y: byte(icon.Y), Rotation: icon.Rotation & 15, Label: text.Clip(lang.Plain(icon.Name), 96), Colour: mapPixel(8*4 + 2)}
	if icon.Type >= 10 && icon.Type <= 25 {
		d.Type = p.MapDecorationTypeMarkerSign
		d.Colour = mapPixel(byte([...]int{8, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29}[icon.Type-10]*4 + 2))
	}
	return d, true
}

const (
	mapCacheSize = 512
	maxMapFrames = 1024
)

type mapImage struct {
	frames                            int
	pixels                            [128 * 128]byte
	dirty                             image.Rectangle
	icons                             []p.MapDecoration
	scale                             byte
	locked, wanted, updated, received bool
	last                              time.Time
}
type mapFrame struct {
	kind  entity.Type
	image *mapImage
}

func (f *mapFrame) set(img *mapImage) {
	if f.image != nil {
		f.image.frames--
	}
	f.image = img
	if img != nil {
		img.frames++
	}
}

type mapCache struct {
	*session
	images                      map[int32]*mapImage
	frames                      map[int32]*mapFrame
	requests, pictures, markers *rate.Limiter
}

func init() {
	register(func(s *session) {
		m := mapCache{s, make(map[int32]*mapImage), make(map[int32]*mapFrame), rate.NewLimiter(6, 12), rate.NewLimiter(20, 4), rate.NewLimiter(10, 3)}
		pending := make(map[int32]bool)
		on(s, func(worldReset) {
			for _, f := range m.frames {
				f.set(nil)
			}
			clear(m.frames)
			clear(pending)
		})
		on(s, func(java.Reconfiguring) { clear(m.images) })
		on(s, func(spawned) { m.item(s.held(false)); m.item(s.held(true)) })
		on(s, func(e java.MapData) {
			img := m.get(e.ID)
			if img == nil {
				return
			}
			img.apply(e, s.language)
			if pending[e.ID] {
				m.request(e.ID)
				delete(pending, e.ID)
			}
		})
		on(s, func(r *packet.MapInfoRequest) {
			id := int32(r.MapID)
			if int64(id) != r.MapID || !m.requests.Allow() {
				return
			}
			// A client may see the item before Java sends the first image.
			if m.images[id] != nil {
				m.request(id)
			} else if len(pending) < 32 {
				pending[id] = true
			}
		})
		on(s, func(heldChanged) { m.item(s.held(false)); m.item(s.held(true)) })
		on(s, func(e java.EntitySpawn) {
			if t, ok := entity.Lookup(e.Type); ok && (t.Java == "minecraft:item_frame" || t.Java == "minecraft:glow_item_frame") && len(m.frames) < maxMapFrames {
				if previous := m.frames[e.EntityID]; previous != nil {
					previous.set(nil)
				}
				m.frames[e.EntityID] = &mapFrame{kind: t}
			}
		})
		on(s, func(e java.EntityRemove) {
			if f := m.frames[e.EntityID]; f != nil {
				f.set(nil)
				delete(m.frames, e.EntityID)
			}
		})
		on(s, func(e java.EntityMetadata) {
			if f, ok := m.frames[e.EntityID]; ok {
				fields, err := f.kind.DecodeMetadata(e.Data)
				if err != nil {
					return
				}
				for _, field := range fields {
					if stack, ok := field.Data.(items.Stack); ok {
						f.set(m.item(stack))
					}
				}
			}
		})
		on(s, func(tick) { m.flush() })
	})
}

// Moving markers on a wall of maps must not delay pictures the player has not seen yet.
func (m *mapCache) flush() {
	if m.bed.Backlogged() {
		return
	}
	for _, picture := range []bool{true, false} {
		limit := m.markers
		if picture {
			limit = m.pictures
		}
		for id, img := range m.images {
			if !img.wanted || !img.received || !img.updated || img.dirty.Empty() == picture {
				continue
			}
			if !limit.Allow() {
				break
			}
			m.send(img.packet(id, byte(m.terrain.dimension)))
		}
	}
}

func (m *mapCache) item(stack items.Stack) *mapImage {
	for _, component := range stack.Added {
		if items.ComponentName(component.Type) != "minecraft:map_id" {
			continue
		}
		if view, err := m.itemContext().Bedrock(stack, 1); err == nil {
			if id, ok := view.Stack.NBTData["map_uuid"].(int64); ok {
				return m.request(int32(id))
			}
		}
		break
	}
	return nil
}

func (m *mapCache) get(id int32) *mapImage {
	img := m.images[id]
	if img == nil {
		if len(m.images) >= mapCacheSize {
			var victim int32
			var oldest time.Time
			for k, v := range m.images {
				if v.frames > 0 || v.wanted && v.updated {
					continue
				}
				if oldest.IsZero() || v.last.Before(oldest) {
					oldest = v.last
					victim = k
				}
			}
			if !oldest.IsZero() {
				delete(m.images, victim)
			} else if len(m.images) >= mapCacheSize+maxMapFrames {
				// All entries are pinned. Bound memory even if Java never sends an image.
				return nil
			}
		}
		img = &mapImage{}
		m.images[id] = img
	}
	img.last = time.Now()
	return img
}

func (m *mapCache) request(id int32) *mapImage {
	img := m.get(id)
	if img == nil {
		return nil
	}
	img.wanted, img.updated = true, true
	img.dirty = image.Rect(0, 0, 128, 128)
	return img
}

func (img *mapImage) apply(e java.MapData, lang text.Language) {
	// Java repeats the markers of framed maps even when nothing moved.
	scale := min(e.Scale, 4)
	img.updated = img.updated || scale != img.scale || e.Locked != img.locked
	img.scale, img.locked = scale, e.Locked
	if e.Icons != nil {
		var icons []p.MapDecoration
		for _, icon := range e.Icons[:min(len(e.Icons), 128)] {
			if d, ok := decoration(icon, lang); ok {
				icons = append(icons, d)
			}
		}
		img.updated = img.updated || !slices.Equal(icons, img.icons)
		img.icons = icons
	}
	x, y, w, h := int(e.X), int(e.Y), int(e.Width), int(e.Height)
	if w == 0 || h == 0 || x+w > 128 || y+h > 128 || len(e.Colors) != w*h {
		return
	}
	// A patch cannot reconstruct a map that Java sent before cache eviction.
	if !img.received {
		if w != 128 || h != 128 {
			return
		}
		img.received = true
	}
	img.updated = true
	img.dirty = img.dirty.Union(image.Rect(x, y, x+w, y+h))
	for row := range h {
		copy(img.pixels[(y+row)*128+x:], e.Colors[row*w:(row+1)*w])
	}
}

func (img *mapImage) packet(id int32, dimension byte) *packet.ClientBoundMapItemData {
	if !img.received {
		return nil
	}
	objects := make([]p.MapTrackedObject, len(img.icons))
	for i := range objects {
		objects[i].EntityUniqueID = p.Option(int64(i) + 1)
	}
	pk := &packet.ClientBoundMapItemData{MapID: int64(id), Dimension: dimension, Scale: p.Option(img.scale), LockedMap: img.locked, MapsIncludedIn: p.Option([]int64{int64(id)}), Decorations: p.Option(img.icons), TrackedObjects: p.Option(objects)}
	r := img.dirty
	if !r.Empty() {
		pixels := make([]color.RGBA, 0, r.Dx()*r.Dy())
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				pixels = append(pixels, mapPixel(img.pixels[y*128+x]))
			}
		}
		pk.Pixels = p.Option(pixels)
		pk.Width, pk.Height = p.Option(int32(r.Dx())), p.Option(int32(r.Dy()))
		pk.XOffset, pk.YOffset = p.Option(int32(r.Min.X)), p.Option(int32(r.Min.Y))
	}
	img.dirty = image.Rectangle{}
	img.updated = false
	return pk
}

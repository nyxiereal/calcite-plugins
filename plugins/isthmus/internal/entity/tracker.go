package entity

import (
	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"math"
)

// IDs links a Java actor to its current Bedrock binding.
type IDs struct {
	Java       int32
	Runtime    uint64
	Unique     int64
	generation uint64
}

// Tracker belongs to one session's event loop. Runtime ID 1 is reserved for its player.
type Tracker struct {
	next       uint64
	sessionIDs bool
	byJava     map[int32]IDs
	byRuntime  map[uint64]int32
}

const MaxTracked = 8192

// SessionTracker shares the player handler's deterministic runtime ID convention.
// A zero-value Tracker instead allocates monotonically increasing IDs.
func SessionTracker() Tracker { return Tracker{sessionIDs: true} }

// Reset drops both directions, retaining the generation counter for stale removal checks.
func (t *Tracker) Reset(self int32) {
	t.next = max(t.next, 1)
	t.byJava = map[int32]IDs{self: {self, 1, 1, 0}}
	t.byRuntime = map[uint64]int32{1: self}
}
func (t *Tracker) Lookup(id int32) (IDs, bool)       { v, ok := t.byJava[id]; return v, ok }
func (t *Tracker) Java(runtime uint64) (int32, bool) { id, ok := t.byRuntime[runtime]; return id, ok }
func (t *Tracker) Unique(id int32) int64             { return t.byJava[id].Unique }
func (t *Tracker) Add(id int32) (IDs, bool) {
	if v, ok := t.Lookup(id); ok {
		return v, true
	}
	if t.byJava == nil || len(t.byJava) >= MaxTracked || t.next >= math.MaxInt64 {
		return IDs{}, false
	}
	t.next++
	runtime := t.next
	if t.sessionIDs {
		runtime = uint64(uint32(id)) + 2
	}
	v := IDs{id, runtime, int64(runtime), t.next}
	t.byJava[id] = v
	t.byRuntime[v.Runtime] = id
	return v, true
}

// Remove requires the original binding so a late despawn cannot remove a replacement.
func (t *Tracker) Remove(v IDs) bool {
	if v.Runtime <= 1 || t.byJava[v.Java] != v {
		return false
	}
	delete(t.byJava, v.Java)
	delete(t.byRuntime, v.Runtime)
	return true
}

type Part struct {
	IDs
	Name          string
	Width, Height float32
}

// DragonParts reserves all eight Java hit boxes atomically. Remove them with the dragon.
func (t *Tracker) DragonParts(id int32) ([8]Part, bool) {
	var parts [8]Part
	if _, ok := t.Lookup(id); !ok || id > math.MaxInt32-8 || len(t.byJava) > MaxTracked-8 || t.next > math.MaxInt64-8 {
		return parts, false
	}
	for i := range parts {
		if _, ok := t.Lookup(id + int32(i) + 1); ok {
			return parts, false
		}
	}
	for i, name := range [...]string{"head", "neck", "body", "tail1", "tail2", "tail3", "right_wing", "left_wing"} {
		v, _ := t.Add(id + int32(i) + 1)
		parts[i] = Part{v, name, [8]float32{1, 3, 5, 2, 2, 2, 4, 4}[i], [8]float32{1, 3, 3, 2, 2, 2, 2, 2}[i]}
	}
	return parts, true
}

type Rider struct {
	IDs
	Type          Type
	Baby, Sitting bool
}
type Passenger struct {
	Link p.EntityLink
	Seat mgl32.Vec3
}

func (t *Tracker) Passengers(mount Rider, riders []Rider) ([]Passenger, bool) {
	if mount.Runtime == 0 || mount.IDs != t.byJava[mount.IDs.Java] || len(riders) > 64 {
		return nil, false
	}
	out := make([]Passenger, len(riders))
	seen := map[uint64]bool{mount.Runtime: true}
	for i, r := range riders {
		if r.Runtime == 0 || r.IDs != t.byJava[r.IDs.Java] || seen[r.Runtime] {
			return nil, false
		}
		seen[r.Runtime] = true
		kind := byte(p.EntityLinkPassenger)
		if i == 0 {
			kind = p.EntityLinkRider
		}
		out[i] = Passenger{p.EntityLink{RiddenEntityUniqueID: mount.Unique, RiderEntityUniqueID: r.Unique, Type: kind}, seat(mount, r, i, len(riders))}
	}
	return out, true
}

func seat(m, r Rider, i, n int) mgl32.Vec3 {
	parent, child := m.Type.name(), r.Type.name()
	h := m.Type.Height
	if m.Baby {
		h *= .5
	}
	x, y, z := float32(0), h*.75, float32(0)
	switch parent {
	case "camel", "camel_husk":
		y = h - .6
		z = .5
		if m.Baby {
			y = h - .35
		}
		if i > 0 {
			z = -.7
		}
		if m.Sitting {
			y -= 1.43
			if m.Baby {
				y += .715
			}
		}
	case "chicken":
		y = h * .5
		z = -.1
	case "spider", "cave_spider":
		y = h * .5
	case "donkey", "mule":
		y -= .25
	case "trader_llama", "llama":
		y = h * .6
		z = -.3
	case "piglin":
		y = h * .92
	case "phantom":
		y = h * .35
	case "player", "mannequin":
		y = h - m.Type.Offset
	case "ravager":
		y = 2.1
	case "skeleton_horse":
		y -= .1875
	case "sniffer":
		y = 1.8
	case "strider":
		y = h - .19
	case "hoglin", "zoglin":
		y = h - .15
		if m.Baby {
			y -= .05
		}
	case "happy_ghast":
		x = [4]float32{0, -1.7, 0, 1.7}[i%4]
		z = [4]float32{1.7, 0, -1.7, 0}[i%4]
		y = 3.4
	}
	if m.Type.BoatVariant >= 0 {
		y = -h * .5
		if m.Type.BoatVariant != 7 {
			y -= .1
		}
		if m.Type.Bedrock == "minecraft:chest_boat" {
			x = .15
		}
		if m.Type.BoatVariant == 7 {
			y += .25
		}
		if n > 1 {
			x = .2
			if i > 0 {
				x = -.6
			}
		}
	}
	if m.Type.Offset == .35 {
		y = -h * .5
	}
	switch child {
	case "text_display":
		return mgl32.Vec3{0, .2, 0}
	case "allay", "vex":
		y += .4
	case "skeleton", "stray", "wither_skeleton":
		y -= .6
	case "armor_stand", "endermite", "silverfish":
		y += .1
	case "zombie", "husk", "drowned", "zombie_villager", "piglin", "piglin_brute", "zombified_piglin":
		if !r.Baby {
			y -= .45
		}
	case "evoker", "illusioner", "pillager", "ravager", "vindicator", "witch":
		y -= .45
	case "player", "mannequin":
		y += r.Type.Offset - .35
	case "shulker":
		if m.Type.BoatVariant >= 0 || m.Type.Offset == .35 {
			y = .1875
		}
		y += r.Type.Height * .5
	case "falling_block":
		y += .995
	}
	if r.Type.BoatVariant >= 0 || r.Type.Offset == .35 {
		y += r.Type.Height * .5
	}
	return mgl32.Vec3{x, y, z}
}

// Reassign replaces an ID the client has already retired after a pickup or lava contact.
func (t *Tracker) Reassign(old IDs) (IDs, bool) {
	if old.Runtime <= 1 || t.byJava[old.Java] != old || t.next >= 1<<46 {
		return IDs{}, false
	}
	t.next++
	runtime := t.next
	if t.sessionIDs {
		runtime += 1 << 32
	}
	next := IDs{old.Java, runtime, int64(runtime), t.next}
	delete(t.byRuntime, old.Runtime)
	t.byRuntime[runtime] = old.Java
	t.byJava[old.Java] = next
	return next, true
}

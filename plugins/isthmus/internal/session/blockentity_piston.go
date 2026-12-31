package session

import (
	"reflect"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The movement handler requests nearby moving shapes in world coordinates.
type dynamicCollisions struct{ boxes []world.Box }

type pistonMotion struct {
	base              model.BlockPos
	face              int32
	sticky, extending bool
	step              int
	blocks            []model.BlockChange
}
type lid struct {
	direction model.BlockPos
	opening   bool
	step      int
}
type movingBlocks struct {
	*session
	arms map[model.BlockPos]*pistonMotion
	lids map[model.BlockPos]*lid
}

func init() {
	register(func(s *session) {
		m := &movingBlocks{s, make(map[model.BlockPos]*pistonMotion), make(map[model.BlockPos]*lid)}
		on(s, func(worldReset) { clear(m.arms); clear(m.lids) })
		on(s, m.start)
		on(s, m.advance)
		on(s, m.shapes)
	})
}

func (m *movingBlocks) start(e java.BlockEvent) {
	state, ok := m.block(e.Pos)
	if !ok {
		return
	}
	info := world.Info(state)
	if info.BlockID != e.BlockID {
		return
	}
	if strings.HasSuffix(info.Name, "shulker_box") {
		l := m.lids[e.Pos]
		if l == nil {
			if e.Param == 0 || len(m.lids) >= 128 {
				return
			}
			facing := world.ActorProperties(state)["facing"]
			for i, name := range [...]string{"down", "up", "north", "south", "west", "east"} {
				if name == facing {
					l = &lid{direction: adjacent(model.BlockPos{}, int32(i))}
					m.lids[e.Pos] = l
					break
				}
			}
		}
		if l != nil {
			l.opening = e.Param > 0
		}
		return
	}
	if (info.Name != "minecraft:piston" && info.Name != "minecraft:sticky_piston") || e.Action > 2 || e.Param > 5 || len(m.arms) >= 64 {
		return
	}
	a := &pistonMotion{base: e.Pos, face: int32(e.Param), sticky: info.Name == "minecraft:sticky_piston", extending: e.Action == 0}
	if a.extending || (a.sticky && e.Action == 1) {
		a.collect(m.session)
	}
	m.arms[e.Pos] = a
	m.send(a.arm())
}

func (a *pistonMotion) travel() int32 {
	if a.extending {
		return a.face
	}
	return a.face ^ 1
}

// Java announces the piston before replacing the sources with moving states.
// Retain at most the vanilla push limit. Never mutate the authoritative column.
func (a *pistonMotion) collect(s *session) {
	first := adjacent(a.base, a.face)
	if !a.extending {
		first = adjacent(first, a.face)
	}
	seen := map[model.BlockPos]bool{a.base: true}
	var visit func(model.BlockPos, string)
	visit = func(pos model.BlockPos, from string) {
		if len(a.blocks) >= 12 || seen[pos] {
			return
		}
		id, ok := s.block(pos)
		if !ok || id == 0 {
			return
		}
		info := world.Info(id)
		if info.Hardness < 0 || info.Name == "minecraft:piston_head" || info.Name == "minecraft:moving_piston" || world.Collision(id) == world.Liquid {
			return
		}
		sticky := info.Name == "minecraft:slime_block" || info.Name == "minecraft:honey_block"
		if sticky && from != "" && from != info.Name {
			return
		}
		seen[pos] = true
		a.blocks = append(a.blocks, model.BlockChange{Pos: pos, State: id})
		visit(adjacent(pos, a.travel()), "")
		if sticky {
			for face := range int32(6) {
				visit(adjacent(pos, face), info.Name)
			}
		}
	}
	visit(first, "")
}

func (a *pistonMotion) arm() *packet.BlockActorData {
	progress, last := min(float32(a.step)/2, 1), min(float32(max(0, a.step-1))/2, 1)
	state := byte(1)
	if a.step >= 3 {
		state = 2
	}
	if !a.extending {
		progress, last = 1-progress, 1-last
		state = 3
		if a.step >= 3 {
			state = 0
		}
	}
	attached := make([]int32, 0, len(a.blocks)*3)
	if a.step < 3 {
		for _, c := range a.blocks {
			attached = append(attached, c.Pos.X, c.Pos.Y, c.Pos.Z)
		}
	}
	// gophertunnel encodes Go slices as TAG_List, but pistons require TAG_Int_Array.
	positions := reflect.New(reflect.ArrayOf(len(attached), reflect.TypeFor[int32]())).Elem()
	reflect.Copy(positions, reflect.ValueOf(attached))
	var sticky byte
	if a.sticky {
		sticky = 1
	}
	return actorData("PistonArm", a.base, map[string]any{
		"Sticky": sticky, "State": state, "NewState": state, "Progress": progress, "LastProgress": last,
		"AttachedBlocks": positions.Interface(), "isMovable": byte(0),
	})
}

func (a *pistonMotion) moved(c model.BlockChange) *packet.BlockActorData {
	var expanding byte
	if a.extending {
		expanding = 1
	}
	return actorData("MovingBlock", adjacent(c.Pos, a.travel()), map[string]any{
		"movingBlock": world.MovingBlock(c.State), "movingBlockExtra": world.MovingBlock(0),
		"pistonPosX": a.base.X, "pistonPosY": a.base.Y, "pistonPosZ": a.base.Z, "expanding": expanding, "isMovable": byte(1),
	})
}

func (m *movingBlocks) advance(tick) {
	for pos, l := range m.lids {
		state, ok := m.block(pos)
		if !ok || !strings.HasSuffix(world.Info(state).Name, "shulker_box") {
			delete(m.lids, pos)
			continue
		}
		if l.opening {
			l.step = min(10, l.step+1)
		} else {
			l.step--
			if l.step <= 0 {
				delete(m.lids, pos)
			}
		}
	}
	budget := 96
	for pos, a := range m.arms {
		id, ok := m.block(pos)
		name := world.Info(id).Name
		if !ok || (name != "minecraft:piston" && name != "minecraft:sticky_piston" && name != "minecraft:moving_piston") {
			delete(m.arms, pos)
			continue
		}
		a.step++
		if a.step == 1 {
			for _, c := range a.blocks {
				dst, _ := m.block(adjacent(c.Pos, a.travel()))
				if budget > 0 && world.Info(dst).Name == "minecraft:moving_piston" {
					m.send(a.moved(c))
					budget--
				}
			}
		}
		m.send(a.arm())
		if a.step >= 3 {
			delete(m.arms, pos)
		}
	}
}

func (m *movingBlocks) shapes(e *dynamicCollisions) {
	for pos, l := range m.lids {
		if inReach(m.pos.Pos, pos, 4) {
			e.boxes = append(e.boxes, collision.Shulker(pos, l.direction, float64(l.step)/10))
		}
	}
	for _, a := range m.arms {
		dir := adjacent(model.BlockPos{}, a.travel())
		progress := float64(a.step) / 2
		for _, c := range a.blocks {
			if inReach(m.pos.Pos, c.Pos, 4) {
				dst := adjacent(c.Pos, a.travel())
				e.boxes = collision.Piston(e.boxes, c.State, dst, dir, progress)
			}
		}
		if inReach(m.pos.Pos, a.base, 4) {
			// Protocol 779's long piston head states, in Java face order.
			id := [6]uint32{2407, 2403, 2387, 2395, 2399, 2391}[a.face]
			dst := a.base
			if a.extending {
				dst = adjacent(dst, a.face)
			}
			e.boxes = collision.Piston(e.boxes, id, dst, dir, progress)
		}
	}
}

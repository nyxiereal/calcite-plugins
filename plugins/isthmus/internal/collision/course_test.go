package collision

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	df "github.com/df-mc/dragonfly/server/world"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world/data"
)

type obstacle struct {
	id         uint32
	command    string
	neighbours map[cube.Pos]df.Block
}

func (o obstacle) Block(p cube.Pos) df.Block {
	if b := o.neighbours[p]; b != nil {
		return b
	}
	return block.Air{}
}

func course(t *testing.T) []obstacle {
	f, err := os.Open("../world/facts.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var facts data.Table
	if err = json.NewDecoder(z).Decode(&facts); err != nil {
		t.Fatal(err)
	}
	seen := make(map[uint16]bool)
	var out []obstacle
	for id, state := range facts.States {
		if seen[state.Collision] {
			continue
		}
		seen[state.Collision] = true
		name := facts.Names[state.BlockID]
		b := facts.Blocks[name]
		var props []string
		o := obstacle{uint32(id), name, map[cube.Pos]df.Block{}}
		for k, options := range b.Values {
			stride := uint32(1 << 31)
			for _, offset := range options {
				if offset > 0 {
					stride = min(stride, offset)
				}
			}
			for v, offset := range options {
				if (uint32(id)-b.Base)/stride%uint32(len(options)) != offset/stride {
					continue
				}
				props = append(props, k+"="+v)
				if v == "low" || v == "tall" || v == "true" {
					if pos, ok := map[string]cube.Pos{"west": {-1, 0, 0}, "east": {1, 0, 0}, "north": {0, 0, -1}, "south": {0, 0, 1}}[k]; ok {
						o.neighbours[pos] = block.Stone{}
					}
				}
			}
		}
		slices.Sort(props)
		if len(props) > 0 {
			o.command += "[" + strings.Join(props, ",") + "]"
		}
		out = append(out, o)
	}
	return out
}

func (o obstacle) bedrock() ([]world.Box, bool) {
	reg := df.DefaultBlockRegistry
	reg.Finalize()
	rid := world.NetworkID(o.id)
	if world.UseBlockNetworkIDHashes {
		rid, _ = reg.HashToRuntimeID(rid)
	}
	b, ok := reg.BlockByRuntimeID(rid)
	if !ok || reflect.TypeOf(b).Name() == "unknownBlock" {
		return nil, false
	}
	if _, ok := b.(block.ShulkerBox); ok {
		b = block.NewShulkerBox()
	}
	o.neighbours[cube.Pos{}] = b
	var out []world.Box
	for _, bb := range b.Model().BBox(cube.Pos{}, o) {
		l, h := bb.Min(), bb.Max()
		out = append(out, world.Box{l[0], l[1], l[2], h[0], h[1], h[2]})
	}
	return out, true
}

func (o obstacle) lookup(p model.BlockPos) (uint32, bool) {
	if p.Y < 0 {
		return 1, true
	}
	if p == (model.BlockPos{}) {
		return o.id, true
	}
	return 0, true
}

// Walk a straight lane at 1/8 block per tick. Jump before a high obstacle,
// with one level of jump boost for fences. Resolve each proposed footfall.
func (o obstacle) walk(t *testing.T, reverse bool, shape []world.Box, bedrock bool, move func(model.Vec3, Result)) {
	t.Helper()
	start, dir := -.75, 1.
	if reverse {
		start, dir = 1.75, -1
	}
	last := model.Vec3{X: start, Z: .5}
	end := start + dir*2.5
	ground := true
	velocity := 0.
	highest := 0.
	for _, b := range shape {
		highest = max(highest, b[4])
	}
	for tick := range 64 {
		x := last.X + dir*min(.125, math.Abs(end-last.X))
		top := 0.
		for _, b := range shape {
			if x+.3 > b[0] && x-.3 < b[3] && .8 > b[2] && .2 < b[5] {
				top = max(top, b[4])
			}
		}
		jump := ground && (tick == 0 && highest > .6 || top > last.Y+.6)
		if jump {
			velocity = .42
			if highest > 1.25 {
				velocity = .52
			}
		}
		y := last.Y + velocity
		if y < top {
			if last.Y >= top-1e-5 || ground && top-last.Y <= .6 {
				y = top
			} else {
				x = last.X
			}
		}
		target := model.Vec3{X: x, Y: y, Z: .5}
		if bedrock {
			target.X = float64(float32(x))
			target.Y = float64(float32(y+1.62) - 1.62)
		}
		r := Resolve(last, target, Input{Ground: ground, Jump: jump}, o.lookup)
		move(last, r)
		velocity = (velocity - .08) * .98
		if r.OnGround {
			velocity = 0
		}
		// The client may have no obstacle where Java has a wall. Jump on contact.
		if (r.OnGround || math.Abs(top-r.Pos.Y) < 1e-5) && r.Horizontal && math.Abs(last.X-r.Pos.X) < 1e-6 {
			velocity = .52
		}
		last, ground = r.Pos, r.OnGround
		if last.X == end && last.Y == 0 {
			return
		}
	}
	t.Fatalf("did not finish %s at %v", o.command, last)
}

// Independent single-obstacle check of Calcite's two rejection conditions.
// The server ignores vertical residual and permits up to .25 horizontal error.
func accepted(last, p model.Vec3, shape []world.Box) error {
	if p.Y < -1e-5 || math.Abs(p.X-last.X) > 10 || p.Z != last.Z {
		return fmt.Errorf("outside course")
	}
	endX := p.X
	for _, box := range shape {
		if box[2] >= .8 || box[5] <= .2 || p.Y >= box[4]-1e-5 || p.Y+1.8 <= box[1]+1e-5 {
			continue
		}
		if p.X+.3 > box[0]+1e-5 && p.X-.3 < box[3]-1e-5 {
			return fmt.Errorf("new overlap %v", box)
		}
		if last.X+.3 <= box[0]+1e-7 {
			endX = min(endX, box[0]-.3)
		}
		if last.X-.3 >= box[3]-1e-7 {
			endX = max(endX, box[3]+.3)
		}
	}
	if math.Abs(endX-p.X) > .25 {
		return fmt.Errorf("horizontal residual %f", endX-p.X)
	}
	return nil
}

func TestCourse(t *testing.T) {
	shapes := course(t)
	bed, steps, adjusted := 0, 0, 0
	for _, o := range shapes {
		java := world.CollisionBoxes(o.id, model.BlockPos{})
		check := func(last model.Vec3, r Result) {
			steps++
			if r.Correct {
				adjusted++
			}
			collision := java
			if world.Info(o.id).Name == "minecraft:scaffolding" && last.Y < 1 {
				collision = nil
			}
			if err := accepted(last, r.Pos, collision); err != nil {
				t.Fatalf("%s %v -> %+v: %v", o.command, last, r, err)
			}
		}
		o.walk(t, false, java, false, check)
		if b, ok := o.bedrock(); ok {
			bed++
			o.walk(t, true, b, true, check)
		} else {
			o.walk(t, true, nil, true, check)
			o.walk(t, true, []world.Box{{0, 0, 0, 1, 1, 1}}, true, check)
		}
	}
	t.Logf("%d Java shapes, %d Dragonfly models, %d empty and full alternatives, %d moves, %d local corrections", len(shapes), bed, len(shapes)-bed, steps, adjusted)
}

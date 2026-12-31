package collision

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

func state(name string) uint32 {
	id, ok := world.DefaultState("minecraft:" + name)
	if !ok {
		panic(name)
	}
	return id
}

func TestSupport(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input Input
		y     float64
	}{
		{"oak_slab", Input{}, .5}, {"farmland", Input{}, .9375}, {"dirt_path", Input{}, .9375},
		{"soul_sand", Input{}, .875}, {"white_carpet", Input{}, .0625}, {"snow", Input{}, 0},
		{"lily_pad", Input{}, .09375}, {"chest", Input{}, .875}, {"red_bed", Input{}, .5625},
		{"honey_block", Input{}, .9375}, {"cactus", Input{}, .9375}, {"vine", Input{}, 0},
		{"oak_fence", Input{}, 1.5}, {"cobblestone_wall", Input{}, 1.5}, {"glass_pane", Input{}, 1},
		{"scaffolding", Input{}, 1}, {"scaffolding", Input{Sneak: true}, 0},
		{"powder_snow", Input{LeatherBoots: true}, 1}, {"powder_snow", Input{LeatherBoots: true, Sneak: true}, 0},
		{"powder_snow", Input{FallDistance: 3}, float64(float32(.9))},
	} {
		o := obstacle{id: state(tc.name)}
		r := Resolve(model.Vec3{X: .5, Y: 2, Z: .5}, model.Vec3{X: .5, Z: .5}, tc.input, o.lookup)
		if !r.OnGround || r.Pos.Y != tc.y {
			t.Errorf("%s %+v, want %v", tc.name, r, tc.y)
		}
	}
}

func TestStepsAndWalls(t *testing.T) {
	last := model.Vec3{X: -.4, Z: .85}
	to := model.Vec3{X: .25, Z: .85}
	o := obstacle{id: state("oak_stairs")}
	r := Resolve(last, to, Input{Ground: true}, o.lookup)
	if !r.OnGround || r.Pos.Y != .5 || !r.Correct || r.Horizontal {
		t.Fatalf("lower stair %+v", r)
	}
	to.Z = .25
	r = Resolve(r.Pos, to, Input{Ground: true}, o.lookup)
	if r.Pos.Y != 1 || !r.OnGround {
		t.Fatalf("upper stair %+v", r)
	}
	o.id = state("stone")
	r = Resolve(last, to, Input{Ground: true}, o.lookup)
	if !r.Horizontal || !r.OnGround || !r.Correct || r.Pos.X != -half {
		t.Fatalf("wall %+v", r)
	}
	r = Resolve(last, to, Input{NoClip: true}, o.lookup)
	if r.Pos != to || r.Correct {
		t.Fatal(r)
	}
	o.id = state("soul_sand")
	last = model.Vec3{X: .5, Y: .875, Z: .5}
	to = last
	to.Y = 1
	r = Resolve(last, to, Input{Ground: true}, o.lookup)
	if r.Pos != last || !r.OnGround || r.Correct {
		t.Fatalf("surface mismatch %+v", r)
	}
}

func TestPoseAndEdges(t *testing.T) {
	floor := func(p model.BlockPos) (uint32, bool) {
		if p.Y == -1 && p.X < 1 {
			return 1, true
		}
		return 0, true
	}
	a, b := model.Vec3{X: .9}, model.Vec3{X: 1.75}
	r := Resolve(a, b, Input{Ground: true, Sneak: true}, floor)
	if !r.OnGround || r.Pos.X >= 1.3 || r.Pos.X < 1.24 {
		t.Fatal(r)
	}
	r = Resolve(a, b, Input{Border: &Border{-1, -2, 1.5, 2}}, floor)
	if r.Pos.X != 1.5-half || !r.Horizontal || !r.Correct {
		t.Fatal(r)
	}
	roof := []world.Box{{1.25, 1, -1, 2, 2, 1}}
	for _, in := range []Input{{Crawl: true}, {Glide: true}, {Swim: true}, {Height: .9}, {Sneak: true}, {}} {
		in.Dynamic = roof
		r = Resolve(a, b, in, floor)
		if r.Horizontal != (in.height() > 1) {
			t.Fatal(in, r)
		}
	}
	r = Resolve(a, b, Input{}, nil)
	if !r.Unloaded || r.Correct || r.Pos != b {
		t.Fatal(r)
	}
	r = Resolve(a, model.Vec3{X: 20}, Input{}, nil)
	if !r.Correct || r.Pos != a {
		t.Fatal(r)
	}
}

func TestDynamic(t *testing.T) {
	for _, tc := range []struct {
		box world.Box
		top float64
	}{
		{Boat(model.Vec3{X: .5, Z: .5}), .5625},
		{Shulker(model.BlockPos{}, model.BlockPos{Y: 1}, .5), 1.25},
		{Piston(nil, 1, model.BlockPos{Y: 1}, model.BlockPos{Y: 1}, .5)[0], 1.5},
	} {
		o := obstacle{id: state("water")}
		r := Resolve(model.Vec3{X: .5, Y: 2, Z: .5}, model.Vec3{X: .5, Z: .5}, Input{Dynamic: []world.Box{tc.box}}, o.lookup)
		if r.Pos.Y != tc.top || !r.OnGround {
			t.Fatal(r)
		}
	}
}

func TestNegativeFloat(t *testing.T) {
	const y = -60.0625
	feet := float64(float32(y+1.62) - 1.62)
	r := Resolve(model.Vec3{Y: y}, model.Vec3{Y: feet}, Input{Ground: true}, func(p model.BlockPos) (uint32, bool) {
		if p.Y == -61 {
			return state("farmland"), true
		}
		return 0, true
	})
	if !r.OnGround || r.Pos.Y != y || r.Correct {
		t.Fatal(r)
	}
}

func FuzzResolve(f *testing.F) {
	f.Add(uint32(1), .3, -.25, .25, true)
	f.Add(^uint32(0), math.NaN(), math.Inf(1), 1., false)
	f.Fuzz(func(t *testing.T, id uint32, x, y, z float64, sneak bool) {
		o := obstacle{id: id}
		r := Resolve(model.Vec3{X: -.5, Z: .5}, model.Vec3{X: x, Y: y, Z: z}, Input{Ground: true, Sneak: sneak}, o.lookup)
		if !valid(r.Pos) {
			t.Fatal(r)
		}
	})
}

func BenchmarkResolve(b *testing.B) {
	for _, name := range []string{"air", "oak_slab", "oak_stairs", "stone"} {
		o := obstacle{id: state(name)}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Resolve(model.Vec3{X: -.4, Z: .5}, model.Vec3{X: -.15, Z: .5}, Input{Ground: true}, o.lookup)
			}
		})
	}
}

func TestFloat32BedStep(t *testing.T) {
	o := obstacle{id: state("white_bed")}
	to := model.Vec3{X: -.2, Y: float64(float32(.5625+1.62) - 1.62), Z: .5}
	r := Resolve(model.Vec3{X: -.4, Z: .5}, to, Input{Ground: true}, o.lookup)
	if r.Pos.Y != .5625 || !r.OnGround || r.Horizontal || r.Correct {
		t.Fatal(r)
	}
}

func TestThinFaces(t *testing.T) {
	for _, name := range []string{"oak_door", "ladder"} {
		o := obstacle{id: state(name)}
		r := Resolve(model.Vec3{X: .5, Z: .4}, model.Vec3{X: .5, Z: 1.2}, Input{Climb: name == "ladder"}, o.lookup)
		if !r.Horizontal || r.Pos.Z != .8125-half {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	for _, tc := range []struct {
		id uint32
		y  float64
	}{
		{state("oak_trapdoor"), .1875}, {state("snow") + 4, .5}, {state("bamboo"), 1}, {state("cauldron"), .25},
	} {
		o := obstacle{id: tc.id}
		r := Resolve(model.Vec3{X: .5, Y: 2, Z: .5}, model.Vec3{X: .5, Z: .5}, Input{}, o.lookup)
		if !r.OnGround || r.Pos.Y != tc.y {
			t.Errorf("%s: %+v", world.Info(o.id).Name, r)
		}
	}
}

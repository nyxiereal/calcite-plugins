// Package collision resolves Bedrock feet positions against Java block shapes.
package collision

import (
	"math"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

type Border struct{ MinX, MinZ, MaxX, MaxZ float64 }

type Input struct {
	Sneak, Swim, Crawl, Glide, Jump, Climb bool
	Ground, Fly, NoClip, LeatherBoots      bool
	Height, StepHeight, FallDistance       float64
	Border                                 *Border
	Dynamic                                []world.Box // absolute boat, piston and open shulker boxes
}

type Result struct {
	Pos                                     model.Vec3
	OnGround, Horizontal, Correct, Unloaded bool
}

const (
	half     = float64(float32(.3))
	epsilon  = 1e-7
	rounding = .0001
)

func (in Input) height() float64 {
	switch {
	case in.Height > 0 && in.Height <= 8:
		return float64(float32(in.Height))
	case in.Swim || in.Crawl || in.Glide:
		return float64(float32(.6))
	case in.Sneak:
		return 1.5
	default:
		return float64(float32(1.8))
	}
}

func body(p model.Vec3, height float64) world.Box {
	return world.Box{p.X - half, p.Y, p.Z - half, p.X + half, p.Y + height, p.Z + half}
}

func valid(p model.Vec3) bool {
	return math.Abs(p.X) <= 3e7 && math.Abs(p.Y) <= 2e7 && math.Abs(p.Z) <= 3e7
}

// Resolve consumes one movement tick. Ground describes the last accepted move.
// Missing blocks are treated as empty and reported to the caller.
func Resolve(last, reported model.Vec3, in Input, block func(model.BlockPos) (uint32, bool)) Result {
	if !valid(last) {
		return Result{Correct: true}
	}
	dx, dy, dz := reported.X-last.X, reported.Y-last.Y, reported.Z-last.Z
	limit := 100.
	if in.Glide {
		limit = 300
	}
	if !valid(reported) || dx*dx+dy*dy+dz*dz > limit {
		return Result{Pos: last, Correct: true, OnGround: in.Ground}
	}
	if in.NoClip {
		return Result{Pos: reported}
	}
	height := in.height()
	step := in.StepHeight
	if !(step > 0 && step <= 4) {
		step = float64(float32(.6))
	}
	if in.Fly || in.Swim || in.Glide || in.Climb {
		step = 0
	}
	start := body(last, height)
	var local [64]world.Box
	boxes, missing := gather(local[:0], last, reported, height, step, in, block)
	if b := in.Border; b != nil && b.MinX+2*half < b.MaxX && b.MinZ+2*half < b.MaxZ {
		// A player teleported outside the border must be able to return.
		dx = max(min(b.MinX+half-last.X, 0), min(max(b.MaxX-half-last.X, 0), dx))
		dz = max(min(b.MinZ+half-last.Z, 0), min(max(b.MaxZ-half-last.Z, 0), dz))
	}
	// Subtracting the Bedrock eye offset can place a step just below its top.
	// Normalize before horizontal clipping so the step does not become a wall.
	if math.Abs(dy) < rounding {
		dy = 0
	}
	for _, box := range boxes {
		if math.Abs(reported.Y-box[4]) <= rounding && reported.X+half > box[0]+epsilon && reported.X-half < box[3]-epsilon && reported.Z+half > box[2]+epsilon && reported.Z-half < box[5]-epsilon {
			dy = box[4] - last.Y
			break
		}
	}
	if in.Sneak && step > 0 && dy <= 0 && !missing {
		dx, dz = backOff(start, boxes, dx, dz, step, in)
	}
	y := clip(boxes, start, 1, dy)
	base := shift(start, 1, y)
	x, z := horizontal(boxes, base, dx, dz)
	if step > 0 && (in.Ground || y > dy) && y <= 0 && (x != dx || z != dz) {
		// Use the lowest reachable top that improves horizontal travel, even under a low ceiling.
		up := clip(boxes, base, 1, step)
		best := math.Inf(1)
		for _, box := range boxes {
			rise := box[4] - base[1]
			if rise <= epsilon || rise > up+epsilon || rise >= best {
				continue
			}
			sx, sz := horizontal(boxes, shift(base, 1, rise), dx, dz)
			if sx*sx+sz*sz > x*x+z*z {
				best = rise
			}
		}
		if !math.IsInf(best, 1) {
			y += best
			x, z = horizontal(boxes, shift(base, 1, best), dx, dz)
		}
	}
	p := model.Vec3{X: last.X + x, Y: last.Y + y, Z: last.Z + z}
	// Bedrock stands above Java's farmland, paths, soul sand and snow by up to 1/8.
	down := rounding
	if y <= dy+epsilon && in.Ground && !in.Fly && !in.Swim && !in.Jump && !in.Climb && !in.Glide && dy <= .125+rounding {
		down += .125
	}
	drop := clip(boxes, body(p, height), 1, -down)
	ground := drop > -down
	if ground {
		p.Y += drop
	}
	// Calcite checks the two deflated boxes separately after resolving the move.
	// Keep a player already inside a shape free to leave it.
	goal := body(p, height)
	for _, box := range boxes {
		if intersects(goal, box, 1e-5) && !intersects(start, box, 1e-5) {
			return Result{Pos: last, OnGround: in.Ground, Correct: true, Horizontal: true, Unloaded: missing}
		}
	}
	ex, ez := p.X-reported.X, p.Z-reported.Z
	wall := math.Abs(ex) > epsilon || math.Abs(ez) > epsilon
	// Do not repeatedly teleport Bedrock onto a surface it renders at a different height.
	ey := p.Y - reported.Y
	correct := ex*ex+ey*ey+ez*ez > .25*.25
	return Result{Pos: p, OnGround: ground, Horizontal: wall, Correct: correct, Unloaded: missing}
}

func shift(b world.Box, axis int, d float64) world.Box {
	b[axis] += d
	b[axis+3] += d
	return b
}

func intersects(a, b world.Box, e float64) bool {
	return a[3] > b[0]+e && a[0] < b[3]-e && a[4] > b[1]+e && a[1] < b[4]-e && a[5] > b[2]+e && a[2] < b[5]-e
}

func horizontal(boxes []world.Box, b world.Box, dx, dz float64) (float64, float64) {
	if math.Abs(dx) < math.Abs(dz) {
		dz = clip(boxes, b, 2, dz)
		dx = clip(boxes, shift(b, 2, dz), 0, dx)
	} else {
		dx = clip(boxes, b, 0, dx)
		dz = clip(boxes, shift(b, 0, dx), 2, dz)
	}
	return dx, dz
}

func clip(boxes []world.Box, b world.Box, axis int, d float64) float64 {
	if d == 0 {
		return 0
	}
	u, v := (axis+1)%3, (axis+2)%3
	for _, s := range boxes {
		if b[u+3] <= s[u]+epsilon || b[u] >= s[u+3]-epsilon || b[v+3] <= s[v]+epsilon || b[v] >= s[v+3]-epsilon {
			continue
		}
		if d > 0 {
			if gap := s[axis] - b[axis+3]; gap >= -epsilon {
				d = min(d, max(0, gap))
			}
		} else if gap := s[axis+3] - b[axis]; gap <= epsilon {
			d = max(d, min(0, gap))
		}
		if d == 0 {
			break
		}
	}
	return d
}

// A sneaking player backs away from a drop one twentieth of a block at a time.
func backOff(body world.Box, boxes []world.Box, dx, dz, step float64, in Input) (float64, float64) {
	unsupported := func(x, z, depth float64) bool {
		under := world.Box{body[0] + x + epsilon, body[1] - depth - epsilon, body[2] + z + epsilon, body[3] + x - epsilon, body[1], body[5] + z - epsilon}
		for _, box := range boxes {
			if intersects(under, box, 0) {
				return false
			}
		}
		return true
	}
	if !in.Ground && (in.FallDistance >= step || unsupported(0, 0, step-in.FallDistance)) {
		return dx, dz
	}
	reduce := func(d float64) float64 { return math.Copysign(max(0, math.Abs(d)-.05), d) }
	for dx != 0 && unsupported(dx, 0, step) {
		dx = reduce(dx)
	}
	for dz != 0 && unsupported(0, dz, step) {
		dz = reduce(dz)
	}
	for dx != 0 && dz != 0 && unsupported(dx, dz, step) {
		dx, dz = reduce(dx), reduce(dz)
	}
	return dx, dz
}

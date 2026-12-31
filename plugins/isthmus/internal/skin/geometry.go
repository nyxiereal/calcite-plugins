package skin

import (
	"encoding/json"
	"regexp"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var (
	version    = regexp.MustCompile("^[0-9]{1,3}([.][0-9]{1,3}){1,3}$")
	geometryID = regexp.MustCompile("^geometry[.][A-Za-z0-9_.-]{1,118}$")
	boneID     = regexp.MustCompile("^[A-Za-z0-9_. -]{1,64}$")
)

type patch struct {
	Geometry struct {
		Default      string `json:"default"`
		AnimatedFace string `json:"animated_face,omitempty"`
	} `json:"geometry"`
}

type geometryFile struct {
	Version string     `json:"format_version"`
	Models  []geometry `json:"minecraft:geometry"`
}

type geometry struct {
	Description struct {
		ID           string    `json:"identifier"`
		Width        int       `json:"texture_width"`
		Height       int       `json:"texture_height"`
		BoundsWidth  float64   `json:"visible_bounds_width,omitempty"`
		BoundsHeight float64   `json:"visible_bounds_height,omitempty"`
		Offset       []float64 `json:"visible_bounds_offset,omitempty"`
	} `json:"description"`
	Bones []bone `json:"bones"`
}
type bone struct {
	Name     string    `json:"name"`
	Parent   string    `json:"parent,omitempty"`
	Pivot    []float64 `json:"pivot,omitempty"`
	Rotation []float64 `json:"rotation,omitempty"`
	Mirror   bool      `json:"mirror,omitempty"`
	Cubes    []cube    `json:"cubes,omitempty"`
}
type cube struct {
	Origin   []float64       `json:"origin"`
	Size     []float64       `json:"size"`
	UV       json.RawMessage `json:"uv"`
	Pivot    []float64       `json:"pivot,omitempty"`
	Rotation []float64       `json:"rotation,omitempty"`
	Mirror   bool            `json:"mirror,omitempty"`
	Inflate  float64         `json:"inflate,omitempty"`
}

func vector(v []float64, n int, min, max float64) bool {
	if len(v) != n {
		return false
	}
	for _, f := range v {
		if !(f >= min && f <= max) {
			return false
		}
	}
	return true
}

func transform(pivot, rotation []float64) bool {
	return (pivot == nil || vector(pivot, 3, -128, 128)) && (rotation == nil || vector(rotation, 3, -360, 360))
}

func (c *cube) normalize() bool {
	if !vector(c.Origin, 3, -128, 128) || !vector(c.Size, 3, 0, 128) || !transform(c.Pivot, c.Rotation) || c.Inflate < -4 || c.Inflate > 4 {
		return false
	}
	var xy []float64
	if json.Unmarshal(c.UV, &xy) == nil && vector(xy, 2, 0, 256) {
		c.UV, _ = json.Marshal(xy)
		return true
	}
	var faces map[string]struct {
		UV   []float64 `json:"uv"`
		Size []float64 `json:"uv_size,omitempty"`
	}
	if json.Unmarshal(c.UV, &faces) != nil || len(faces) == 0 || len(faces) > 6 {
		return false
	}
	for name, f := range faces {
		switch name {
		case "north", "south", "east", "west", "up", "down":
		default:
			return false
		}
		if !vector(f.UV, 2, 0, 256) || f.Size != nil && !vector(f.Size, 2, -256, 256) {
			return false
		}
	}
	c.UV, _ = json.Marshal(faces)
	return true
}

func (g *geometry) validate(cubes *int) bool {
	d := g.Description
	if !geometryID.MatchString(d.ID) || d.Width < 1 || d.Width > 256 || d.Height < 1 || d.Height > 256 || d.BoundsWidth < 0 || d.BoundsWidth > 16 || d.BoundsHeight < 0 || d.BoundsHeight > 16 || d.Offset != nil && !vector(d.Offset, 3, -16, 16) {
		return false
	}
	if len(g.Bones) == 0 || len(g.Bones) > 128 {
		return false
	}
	parents := make(map[string]string, len(g.Bones))
	for _, b := range g.Bones {
		if _, dup := parents[b.Name]; dup || !boneID.MatchString(b.Name) || !transform(b.Pivot, b.Rotation) {
			return false
		}
		parents[b.Name] = b.Parent
		*cubes += len(b.Cubes)
		if *cubes > 256 {
			return false
		}
		for i := range b.Cubes {
			if !b.Cubes[i].normalize() {
				return false
			}
		}
	}
	for name := range parents {
		// A chain that outlives the bone count contains a cycle.
		for steps := 0; name != ""; steps++ {
			p, ok := parents[name]
			if !ok || steps >= len(parents) {
				return false
			}
			name = p
		}
	}
	return true
}

// Only emit fields we understand. The empty file selects a built-in model.
func normalizeGeometry(s *protocol.Skin) bool {
	if !version.Match(s.GeometryDataEngineVersion) {
		return false
	}
	var p patch
	if !boundedJSON(s.SkinResourcePatch) || json.Unmarshal(s.SkinResourcePatch, &p) != nil {
		return false
	}
	if !geometryID.MatchString(p.Geometry.Default) || p.Geometry.AnimatedFace != "" && !geometryID.MatchString(p.Geometry.AnimatedFace) {
		return false
	}
	s.SkinResourcePatch, _ = json.Marshal(p)
	var file geometryFile
	if !boundedJSON(s.SkinGeometry) || json.Unmarshal(s.SkinGeometry, &file) != nil {
		return false
	}
	if len(file.Models) == 0 && file.Version == "" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(s.SkinGeometry, &fields) != nil || len(fields) != 0 {
			return false
		}
		s.SkinGeometry = []byte("{}")
		return p.Geometry.AnimatedFace == "" && (p.Geometry.Default == "geometry.humanoid.custom" || p.Geometry.Default == "geometry.humanoid.customSlim")
	}
	if !version.MatchString(file.Version) || len(file.Models) > 8 {
		return false
	}
	seen := make(map[string]bool)
	cubes := 0
	for i := range file.Models {
		g := &file.Models[i]
		if !g.validate(&cubes) || seen[g.Description.ID] {
			return false
		}
		seen[g.Description.ID] = true
	}
	if !seen[p.Geometry.Default] || p.Geometry.AnimatedFace != "" && !seen[p.Geometry.AnimatedFace] {
		return false
	}
	s.SkinGeometry, _ = json.Marshal(file)
	return len(s.SkinGeometry)+len(s.SkinResourcePatch) <= maxGeometry
}

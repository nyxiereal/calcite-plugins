package entity

import (
	"image/color"
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Hologram anchors Java display text and invisible stand labels independently of equipment.
func (s *State) Hologram(meta p.EntityMetadata, m Motion, id IDs, dimension int32, mount int64, height float32) *p.PrimitiveShape {
	title, _ := meta[p.EntityDataKeyName].(string)
	stand := s.Type.Java == "minecraft:armor_stand"
	if stand && (!meta.Flag(p.EntityDataKeyFlags, p.EntityDataFlagInvisible) || !meta.Flag(p.EntityDataKeyFlags, p.EntityDataFlagAlwaysShowName)) {
		return nil
	}
	if !stand && s.Type.Java != "minecraft:text_display" {
		return nil
	}
	if title == "" {
		return nil
	}
	text := &p.TextShape{Text: title, DepthTest: true, ShowBackface: true, ShowBackfaceText: true}
	shape := &p.PrimitiveShape{
		NetworkID: id.Runtime, Type: p.Option(p.PrimitiveShapeText), DimensionID: p.Option(dimension),
		AttachedToEntityID: p.Option(id.Unique), Scale: p.Option(float32(.25 / .266071429)),
		Colour: p.Option(color.RGBA{R: 255, G: 255, B: 255, A: 255}), ExtraShapeData: text,
	}
	if stand {
		y := s.Type.Height * s.Scale
		if s.integer("CLIENT_FLAGS")&1 != 0 {
			y *= .5
		}
		if s.integer("CLIENT_FLAGS")&16 != 0 {
			y = 0
		}
		shape.Location = p.Option(mgl32.Vec3{0, y - .1414, 0})
		return shape
	}
	flags := s.integer("STYLE_FLAGS")
	text.DepthTest = flags&2 == 0
	bg, ok := s.data["BACKGROUND_COLOR"].(int32)
	if !ok || flags&4 != 0 {
		bg = 0x40000000
	}
	text.BackgroundColour = p.Option(color.RGBA{R: byte(bg >> 16), G: byte(bg >> 8), B: byte(bg), A: byte(bg >> 24)})
	if alpha, ok := s.data["TEXT_OPACITY"].(int32); ok {
		shape.Colour = p.Option(color.RGBA{R: 255, G: 255, B: 255, A: byte(alpha)})
	}
	distance, ok := s.data["VIEW_RANGE"].(float32)
	if !ok {
		distance = 1
	}
	shape.MaxRenderDistance = p.Option(min(1024, max(0, distance*64)))
	width, ok := s.data["LINE_WIDTH"].(int32)
	if !ok {
		width = 200
	}
	text.Text = wrapDisplay(title, width)
	pose := s.integer("BILLBOARD_RENDER_CONSTRAINTS")
	text.UseRotation = pose == 0 || pose == 2
	if pose != 0 {
		m.Pitch = 0
	}
	offset, rotation, scale := s.displayTransform(m, text.UseRotation, strings.Count(text.Text, "\n")+1)
	if mount != 0 {
		shape.AttachedToEntityID = p.Option(mount)
		offset[1] += height - .2
	}
	shape.Location = p.Option(offset)
	shape.Rotation = p.Option(rotation)
	shape.Scale = p.Option(scale)
	return shape
}

// Approximate the Java font advance without embedding client font assets.
func wrapDisplay(value string, width int32) string {
	if width <= 0 {
		return value
	}
	var out strings.Builder
	var x int32
	format := false
	for _, r := range value {
		if r == '§' || format {
			format = !format
			out.WriteRune(r)
			continue
		}
		if r == '\n' {
			x = 0
			out.WriteRune(r)
			continue
		}
		w := int32(6)
		switch r {
		case ' ':
			w = 4
		case 'i', 'l', '!', ',', '.', ':', ';':
			w = 2
		case 't', 'I', '[', ']':
			w = 4
		}
		if x > 0 && x+w > width {
			out.WriteByte('\n')
			x = 0
			if r == ' ' {
				continue
			}
		}
		x += w
		out.WriteRune(r)
	}
	return out.String()
}

func (s *State) displayTransform(m Motion, fixed bool, lines int) (mgl32.Vec3, mgl32.Vec3, float32) {
	q := func(key string) mgl32.Mat4 {
		a, ok := s.data[key].([4]float32)
		if !ok {
			return mgl32.Ident4()
		}
		rot := mgl32.Quat{W: a[3], V: mgl32.Vec3{a[0], a[1], a[2]}}
		if rot.Len() < .0001 {
			return mgl32.Ident4()
		}
		return rot.Normalize().Mat4()
	}
	scale, ok := s.data["SCALE"].([3]float32)
	if !ok {
		scale = [3]float32{1, 1, 1}
	}
	for i, n := range scale {
		scale[i] = min(64, max(-64, n))
	}
	orientation := mgl32.HomogRotate3DY(mgl32.DegToRad(-m.Yaw)).Mul4(mgl32.HomogRotate3DX(mgl32.DegToRad(m.Pitch)))
	matrix := orientation.Mul4(q("LEFT_ROTATION")).Mul4(mgl32.Scale3D(scale[0], scale[1], scale[2])).Mul4(q("RIGHT_ROTATION")).Mul4(mgl32.HomogRotate3DY(math.Pi))
	x, y := matrix.Col(0).Vec3(), matrix.Col(1).Vec3()
	base, _ := s.data["TRANSLATION"].([3]float32)
	offset := mgl32.Vec3(base)
	if fixed {
		offset = orientation.Mul4x1(offset.Vec4(0)).Vec3()
	}
	// Java anchors the bottom edge. Bedrock shifts the anchor up for each extra line.
	offset = offset.Add(y.Mul(.25*float32(lines) - .025))
	offset[1] -= .125 * float32(lines-1)
	sx, sy := x.Len(), y.Len()
	if sx < .0001 || sy < .0001 {
		return offset, mgl32.Vec3{}, 0
	}
	x = x.Mul(1 / sx)
	y = y.Mul(1 / sy)
	z := x.Cross(y)
	degrees := func(a, b float32) float32 { return float32(math.Atan2(float64(a), float64(b)) * 180 / math.Pi) }
	angles := mgl32.Vec3{degrees(y[2], z[2]), degrees(-x[2], x.Vec2().Len()), degrees(x[1], x[0])}
	return offset, angles, (sx + sy) * .5 * (.25 / .266071429)
}

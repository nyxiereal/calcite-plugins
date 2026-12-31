package entity

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects/wire"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

type Villager struct{ Region, Profession, Level int32 }
type Property struct{ Name, Value, Signature string }
type Profile struct {
	Full       bool
	UUID       uuid.UUID
	Name       string
	Properties []Property
	Textures   [3]string
	Slim       *bool
}
type GlobalPos struct {
	Dimension string
	Position  p.BlockPos
}

// Value holds a decoded field. Optional fields use nil when absent.
// Byte, integer, enum and registry serializers use int32.
type Value struct {
	Index byte
	Field
	Data any
}

// DecodeMetadata accepts exactly the bytes after the Java entity ID, including the 0xff terminator.
func (t Type) DecodeMetadata(data []byte) ([]Value, error) {
	if len(data) > 2<<20 || len(t.fields) == 0 {
		return nil, wire.ErrInvalid
	}
	r := wire.Reader{B: data}
	var seen uint64
	var fields []Value
	for r.Err == nil {
		index := r.Byte()
		if index == 255 && r.Err == nil && len(r.B) == 0 {
			return fields, nil
		}
		field, ok := t.Field(index)
		if !ok || seen&(1<<index) != 0 || r.Int() != int32(field.Serializer) {
			return nil, wire.ErrInvalid
		}
		seen |= 1 << index
		fields = append(fields, Value{index, field, decode(&r, field.Serializer)})
	}
	return nil, r.Err
}

func decode(r *wire.Reader, s Serializer) any {
	switch s {
	case BYTE:
		return int32(r.Byte())
	case INT:
		return r.Int()
	case LONG:
		return int64(r.Var(64))
	case FLOAT:
		return r.Float()
	case STRING:
		return r.String(98301)
	case COMPONENT, OPTIONAL_COMPONENT:
		if s == OPTIONAL_COMPONENT && !r.Bool() {
			return nil
		}
		value, n, err := items.DecodeTextComponent(r.B)
		r.Check(err == nil)
		r.Take(n)
		return value
	case ITEM_STACK:
		stack, n, err := items.Decode(r.B)
		r.Check(err == nil && n > 0)
		r.Take(n)
		return stack
	case BOOLEAN:
		return r.Bool()
	case ROTATIONS, VECTOR3:
		return [3]float32{r.Float(), r.Float(), r.Float()}
	case QUATERNION:
		return [4]float32{r.Float(), r.Float(), r.Float(), r.Float()}
	case BLOCK_POS:
		return r.Pos()
	case OPTIONAL_BLOCK_POS:
		if r.Bool() {
			return r.Pos()
		}
	case OPTIONAL_LIVING_ENTITY_REFERENCE:
		if r.Bool() {
			var id uuid.UUID
			copy(id[:], r.Take(16))
			return id
		}
	case OPTIONAL_GLOBAL_POS:
		if r.Bool() {
			return GlobalPos{r.String(256), r.Pos()}
		}
	case OPTIONAL_BLOCK_STATE:
		if v := r.Count(1 << 24); v != 0 {
			return v
		}
	case OPTIONAL_UNSIGNED_INT:
		if v := r.Count(1<<31 - 1); v != 0 {
			return v - 1
		}
	case PARTICLE:
		return particle(r)
	case PARTICLES:
		list := make([]effects.Particle, r.Count(128))
		for i := range list {
			if r.Err != nil {
				break
			}
			list[i] = particle(r)
		}
		return list
	case VILLAGER_DATA:
		return Villager{r.Count(65535), r.Count(65535), r.Count(65535)}
	case RESOLVABLE_PROFILE:
		return profile(r)
	case DIRECTION:
		return r.Count(5)
	case POSE:
		return r.Count(17)
	case HUMANOID_ARM:
		return r.Count(1)
	case DYE_COLOR:
		return r.Count(15)
	case BLOCK_STATE, CAT_VARIANT, CAT_SOUND_VARIANT, COW_VARIANT, COW_SOUND_VARIANT, WOLF_VARIANT, WOLF_SOUND_VARIANT, FROG_VARIANT, PIG_VARIANT, PIG_SOUND_VARIANT, CHICKEN_VARIANT, CHICKEN_SOUND_VARIANT, ZOMBIE_NAUTILUS_VARIANT, PAINTING_VARIANT, SNIFFER_STATE, ARMADILLO_STATE, COPPER_GOLEM_STATE, WEATHERING_COPPER_STATE:
		return r.Count(1 << 24)
	default:
		r.Check(false)
	}
	return nil
}
func particle(r *wire.Reader) effects.Particle {
	v, n, err := effects.DecodeParticle(r.B)
	r.Check(err == nil && n > 0)
	r.Take(n)
	return v
}
func profile(r *wire.Reader) Profile {
	v := Profile{Full: r.Bool()}
	if v.Full {
		copy(v.UUID[:], r.Take(16))
		v.Name = r.String(48)
	} else {
		if r.Bool() {
			v.Name = r.String(48)
		}
		if r.Bool() {
			copy(v.UUID[:], r.Take(16))
		}
	}
	for range r.Count(16) {
		x := Property{Name: r.String(64), Value: r.String(98301)}
		if r.Bool() {
			x.Signature = r.String(4096)
		}
		v.Properties = append(v.Properties, x)
	}
	for i := range v.Textures {
		if r.Bool() {
			v.Textures[i] = r.String(256)
		}
	}
	if r.Bool() {
		b := r.Bool()
		v.Slim = &b
	}
	return v
}

package entity

import (
	"bytes"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects/wire"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func kind(name string) Type {
	for _, t := range types {
		if t.name() == name {
			return t
		}
	}
	return Type{}
}
func sample(s Serializer) []byte {
	switch s {
	case COMPONENT:
		return []byte{8, 0, 1, 'X'}
	case OPTIONAL_COMPONENT:
		return []byte{1, 8, 0, 1, 'Z'}
	case FLOAT:
		return make([]byte, 4)
	case STRING:
		return []byte{2, 'o', 'k'}
	case BLOCK_POS:
		return make([]byte, 8)
	case OPTIONAL_BLOCK_POS:
		return append([]byte{1}, make([]byte, 8)...)
	case OPTIONAL_LIVING_ENTITY_REFERENCE:
		return append([]byte{1}, make([]byte, 16)...)
	case OPTIONAL_GLOBAL_POS:
		return append([]byte{1, 1, 'x'}, make([]byte, 8)...)
	case ROTATIONS, VECTOR3:
		return make([]byte, 12)
	case QUATERNION:
		return make([]byte, 16)
	case RESOLVABLE_PROFILE:
		return []byte{0, 1, 1, 'x', 0, 0, 0, 0, 0, 1, 1}
	case PARTICLES:
		return []byte{1, 0}
	case VILLAGER_DATA:
		return []byte{0, 5, 3}
	case OPTIONAL_BLOCK_STATE, OPTIONAL_UNSIGNED_INT:
		return []byte{1}
	default:
		return []byte{0}
	}
}
func TestSerializers(t *testing.T) {
	if len(serializerNames) != 44 {
		t.Fatal(len(serializerNames))
	}
	for i, name := range serializerNames {
		s := Serializer(i)
		b := sample(s)
		r := wire.Reader{B: b}
		if decode(&r, s) == nil || r.Err != nil || len(r.B) != 0 || s.String() != name {
			t.Errorf("%d %s: %v %x", i, name, r.Err, r.B)
		}
		for n := range b {
			r = wire.Reader{B: b[:n]}
			decode(&r, s)
			if r.Err == nil {
				t.Errorf("%s accepted prefix %d", name, n)
			}
		}
	}
}
func TestTypes(t *testing.T) {
	if TypeCount != 163 || types[161].name() != "player" || types[161].EyeHeight != 1.62 || types[161].Offset != 1.62001 {
		t.Fatal("registry drift")
	}
	for i := range TypeCount {
		typ, ok := Lookup(i)
		if !ok || typ.ID != i || typ.Bedrock == "" || typ.Height < 0 || typ.Width < 0 || typ.EyeHeight < 0 || len(typ.fields) < 8 || len(typ.fields) > 64 {
			t.Fatal(typ)
		}
		var b []byte
		for j, field := range typ.fields {
			b = append(b, byte(j), byte(field.Serializer))
			b = append(b, sample(field.Serializer)...)
		}
		s := typ.NewState(0)
		if err := s.Apply(append(b, 255)); err != nil {
			t.Fatalf("%s %v", typ.Java, err)
		}
		c := Context{Block: func(id uint32) uint32 { return id }}
		v := s.Snapshot(c)
		w := p.NewWriter(new(bytes.Buffer), 0)
		w.EntityMetadata(&v.Metadata)
		if pk := v.Spawn(IDs{Runtime: 2, Unique: 2}, uuid.Nil, Motion{}, c.Items); pk != nil {
			pk.Marshal(w)
		}
		if typ.BoatVariant >= 0 && v.Metadata[p.EntityDataKeyVariant] != typ.BoatVariant {
			t.Error(typ.Java)
		}
	}
}
func TestDeltas(t *testing.T) {
	s := kind("sheep").NewState(0)
	if err := s.Apply([]byte{0, 0, 0xab, 2, 6, 1, 8, 0, 1, 'Q', 16, 8, 1, 18, 0, 19, 255}); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply([]byte{1, 1, 70, 255}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{{0, 0, 0}, {0, 0, 0, 0, 0, 0, 255}, {1, 0, 1, 255}, {255, 0}, {19, 1, 0, 255}, {2, 6, 1, 9, 10, 127, 255, 255, 255, 255}} {
		if s.Apply(bad) == nil {
			t.Errorf("accepted %x", bad)
		}
	}
	m := s.Snapshot(Context{}).Metadata
	for _, i := range []byte{p.EntityDataFlagOnFire, p.EntityDataFlagInvisible, p.EntityDataFlagSprinting, p.EntityDataFlagGliding, p.EntityDataFlagBaby, p.EntityDataFlagSheared} {
		if !m.Flag(p.EntityDataKeyFlags, i) {
			t.Errorf("missing %d", i)
		}
	}
	if m[p.EntityDataKeyColorIndex] != byte(3) || m[p.EntityDataKeyName] != "Q" || m[p.EntityDataKeyAirSupply] != int16(70) {
		t.Error(m)
	}
	cat := kind("cat").NewState(0)
	if err := cat.Apply([]byte{18, 0, 5, 20, 21, 1, 255}); err != nil {
		t.Fatal(err)
	}
	m = cat.Snapshot(Context{Registries: map[string][]string{"minecraft:cat_variant": {"black", "minecraft:jellie"}}}).Metadata
	if m[p.EntityDataKeyVariant] != int32(10) || !m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagTamed) {
		t.Error(m)
	}
}
func TestTracker(t *testing.T) {
	for _, tr := range []Tracker{{}, SessionTracker()} {
		tr.Reset(7)
		self, _ := tr.Lookup(7)
		if tr.Remove(self) || self.Runtime != 1 {
			t.Fatal(self)
		}
		first, _ := tr.Add(-1)
		again, _ := tr.Add(-1)
		if first != again || !tr.Remove(first) {
			t.Fatal(first)
		}
		second, _ := tr.Add(-1)
		if tr.Remove(first) || second == first {
			t.Fatal("stale removal")
		}
		if tr.sessionIDs && second.Runtime != math.MaxUint32+2 {
			t.Fatal(second)
		}
		dragon, _ := tr.Add(100)
		parts, ok := tr.DragonParts(100)
		if !ok || parts[7].Java != 108 {
			t.Fatal(parts)
		}
		if _, ok = tr.DragonParts(100); ok {
			t.Fatal("collision")
		}
		riders := []Rider{{IDs: self, Type: kind("player")}, {IDs: second, Type: kind("pig")}}
		links, ok := tr.Passengers(Rider{IDs: dragon, Type: kind("oak_boat")}, riders)
		if !ok || links[0].Seat == links[1].Seat {
			t.Fatal(links)
		}
		tr.Reset(9)
		if _, ok := tr.Java(second.Runtime); ok {
			t.Fatal(second)
		}
		for i := range int32(MaxTracked - 1) {
			if _, ok := tr.Add(100 + i); !ok {
				t.Fatal(i)
			}
		}
		if _, ok := tr.Add(-3); ok {
			t.Fatal("capacity")
		}
	}
}
func TestEvents(t *testing.T) {
	name, value, ok := AttributeValue(26, 2, []Modifier{{2, 1}, {1, .5}, {0, 1}})
	attr, mapped := Attribute(name, value, 0)
	if !ok || !mapped || attr.Name != "minecraft:movement" || attr.Value != 9 {
		t.Fatal(name, value, attr)
	}
	if _, _, ok = AttributeValue(3, math.NaN(), nil); ok {
		t.Error("NaN")
	}
	if Effect(2, 23, 1, 10, 0, 1) != nil || Effect(2, 34, 2, 10, 3, 1).EffectType != 36 || Animation(2, 1).ActionType != packet.AnimateActionCriticalHit || kind("tnt_minecart").Event(2, 10).EventType != packet.ActorEventCartWithPrimeTNT {
		t.Fatal("event mapping")
	}
	eq := Equipment{}
	s := kind("horse").NewState(0)
	id, _ := items.JavaID("minecraft:saddle")
	if _, err := s.Equip(Context{}, &eq, 2, Saddle, items.Stack{ID: id, Count: 1}); err != nil || !s.Saddled {
		t.Fatal(err)
	}
}
func FuzzMetadata(f *testing.F) {
	for _, typ := range types {
		var b []byte
		for i, field := range typ.fields {
			b = append(b, byte(i), byte(field.Serializer))
			b = append(b, sample(field.Serializer)...)
		}
		f.Add(typ.ID, append(b, 255))
	}
	f.Fuzz(func(t *testing.T, id int32, b []byte) {
		typ, ok := Lookup(id)
		if !ok {
			return
		}
		s := typ.NewState(0)
		if s.Apply(b) == nil {
			v := s.Snapshot(Context{})
			w := p.NewWriter(new(bytes.Buffer), 0)
			w.EntityMetadata(&v.Metadata)
			if shape := s.Hologram(v.Metadata, Motion{}, IDs{Runtime: 42, Unique: 42}, 0, 0, 0); shape != nil {
				shape.Marshal(w)
			}
		}
	})
}

func TestPropertySchemas(t *testing.T) {
	schemas := PropertySchemas()
	if len(schemas) != 6 {
		t.Fatal(len(schemas))
	}
	for _, pk := range schemas {
		data := pk.(*packet.SyncActorProperty).PropertyData
		name := data["type"].(string)
		for i, def := range data["properties"].([]map[string]any) {
			idx, ok := PropertyIndex(name, def["name"].(string))
			if !ok || int(idx) != i || len(def["enum"].([]string)) == 0 {
				t.Fatal(data)
			}
		}
	}
	s := kind("pig").NewState(0)
	props := s.Snapshot(Context{Registries: map[string][]string{"minecraft:pig_variant": {"minecraft:cold"}}, PropertyIndex: PropertyIndex}).Properties.IntegerProperties
	if len(props) != 1 || props[0].Index != 0 || props[0].Value != 2 {
		t.Fatal(props)
	}
}

func TestTranslatedMetadataChanges(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		key         uint32
	}{
		{"sheep", "CUSTOM_NAME", p.EntityDataKeyName},
		{"text_display", "TEXT", p.EntityDataKeyName},
		{"mannequin", "DESCRIPTION", p.EntityDataKeyScore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ := kind(tc.name)
			state := typ.NewState(0)
			state.Render = items.Context{Translations: map[string]string{"a": "First", "b": "Second"}}.Text
			var prefix []byte
			for j, f := range typ.fields {
				if f.Name == tc.field {
					prefix = []byte{byte(j), byte(f.Serializer)}
					if f.Serializer == OPTIONAL_COMPONENT {
						prefix = append(prefix, 1)
					}
					break
				}
			}
			for _, step := range []struct {
				id   byte
				want string
			}{{'a', "First"}, {'b', "Second"}} {
				raw := append(prefix, 10, 8, 0, 9, 't', 'r', 'a', 'n', 's', 'l', 'a', 't', 'e', 0, 1, step.id, 0, 255)
				if err := state.Apply(raw); err != nil {
					t.Fatal(err)
				}
				if got := state.Snapshot(Context{}).Metadata[tc.key]; got != step.want {
					t.Fatalf("got %q, want %q", got, step.want)
				}
			}
			if len(prefix) == 3 {
				if err := state.Apply(append(prefix[:2], 0, 255)); err != nil {
					t.Fatal(err)
				}
				if got := state.Snapshot(Context{}).Metadata[tc.key]; got != "" {
					t.Fatalf("stale label %q", got)
				}
			}
		})
	}
}

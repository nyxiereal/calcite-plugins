package effects

import (
	"reflect"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestSculkTags(t *testing.T) {
	for _, tc := range []struct {
		id, data, event int32
		want            map[string]any
	}{
		{3006, 0, packet.LevelEventSculkChargePop, map[string]any{"x": int32(-2), "y": int32(-38), "z": int32(1)}},
		{3006, 7<<6 | 4 | 16, packet.LevelEventSculkCharge, map[string]any{"x": int32(-2), "y": int32(-38), "z": int32(1), "charge": int16(7), "facing": int16(24)}},
		{3007, 0, packet.LevelEventParticleSculkShriek, map[string]any{"originX": int32(-2), "originY": int32(-38), "originZ": int32(1)}},
	} {
		pk := testContext.Level(tc.id, tc.data, mgl32.Vec3{-1.5, -37.5, 1.5}, false)
		event := pk[0].(*packet.LevelEventGeneric)
		b := append([]byte{10, 0}, event.SerialisedEventData...)
		var got map[string]any
		if err := nbt.Unmarshal(append(b, 0), &got); err != nil || event.EventID != tc.event || !reflect.DeepEqual(got, tc.want) {
			t.Fatal(err, event, got)
		}
		if tc.id == 3007 && pk[1].(*packet.LevelSoundEvent).Position != (mgl32.Vec3{-2, -38, 1}) {
			t.Fatal(pk)
		}
	}
}
func TestEffectOffsets(t *testing.T) {
	pos := mgl32.Vec3{.5, .5, .5}
	for _, tc := range []struct {
		id, data int32
		want     mgl32.Vec3
	}{
		{1501, 0, mgl32.Vec3{0, 1.2, 0}}, {1502, 0, mgl32.Vec3{0, .5, 0}}, {1503, 0, mgl32.Vec3{0, .8125, 0}},
		{2000, 1, mgl32.Vec3{.5, 1, .5}}, {2007, 1, mgl32.Vec3{.5, 0, .5}}, {2009, 0, mgl32.Vec3{0, 1, 0}}, {3013, 1, mgl32.Vec3{0, -.25, 0}},
	} {
		pk := testContext.Level(tc.id, tc.data, pos, false)
		if got := pk[0].(*packet.LevelEvent).Position; got != tc.want {
			t.Fatal(tc.id, got)
		}
		if len(pk) == 2 && pk[1].(*packet.LevelSoundEvent).Position != pos {
			t.Fatal("sound offset", tc.id)
		}
	}
	for _, id := range []int32{3019, 3020} {
		pk := testContext.Level(id, 0, pos, false)
		if pk[0].(*packet.SpawnParticleEffect).ParticleName != "minecraft:trial_spawner_detection_ominous" || len(pk) != 2 {
			t.Fatal(pk)
		}
	}
}

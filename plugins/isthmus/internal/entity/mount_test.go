package entity

import (
	"encoding/json"
	"testing"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestMountControl(t *testing.T) {
	for _, name := range []string{"horse", "donkey", "mule", "camel", "camel_husk", "nautilus", "zombie_nautilus"} {
		s := kind(name).NewState(0)
		if !s.LockJump() {
			t.Error(name)
		}
		s.data["FLAGS"] = int32(6)
		s.Saddled = true
		m := s.Snapshot(Context{}).Metadata
		if s.LockJump() || !m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagKeyboardControlled) || !m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagPowerJump) || m[p.EntityDataKeyContainerType] != byte(p.ContainerTypeHorse) {
			t.Error(name, m)
		}
	}
	if kind("minecart").NewState(0).LockJump() {
		t.Fatal("touch dismount locked")
	}
}
func TestBoatMetadata(t *testing.T) {
	b := kind("oak_boat").NewState(0)
	m := b.Snapshot(Context{}).Metadata
	if !m.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagCollidable-64) || !json.Valid([]byte(m[p.EntityDataKeyBuoyancyData].(string))) || m[p.EntityDataKeyWidth] != float32(.6) {
		t.Fatal(m)
	}
	b.data["PADDLE_LEFT"] = true
	b.Row()
	b.Row()
	b.LocalRider = true
	m = b.Snapshot(Context{}).Metadata
	if m[p.EntityDataKeyRowTimeLeft] != float32(.08) || m[p.EntityDataKeyWidth] != float32(1.375) || m[p.EntityDataKeyHeight] != float32(.5625) {
		t.Fatal(m)
	}
}

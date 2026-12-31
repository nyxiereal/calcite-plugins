package entity

import (
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"testing"
)

func TestBedAndClimb(t *testing.T) {
	s := kind("player").NewState(0)
	for _, sleep := range []bool{false, true, false} {
		if sleep {
			s.data["SLEEPING_POS"] = p.BlockPos{1, 2, 3}
		} else {
			delete(s.data, "SLEEPING_POS")
		}
		m := s.Snapshot(Context{}).Metadata
		if m[p.EntityDataKeyPlayerFlags] != map[bool]byte{true: 2}[sleep] || !m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagClimb) || !m.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagHiddenWhenInvisible-64) || !m.Flag(p.EntityDataKeyFlagsTwo, p.EntityDataFlagPushTowardsClosestSpace-64) {
			t.Fatal(m)
		}
	}
	if kind("salmon").NewState(0).Snapshot(Context{}).Metadata.Flag(p.EntityDataKeyFlags, p.EntityDataFlagClimb) {
		t.Fatal("fish can climb")
	}
}

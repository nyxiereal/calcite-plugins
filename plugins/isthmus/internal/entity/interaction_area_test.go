package entity

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Bedrock multiplies the hit box by the scale, so nobody can click an interaction at scale 0.
func TestInteractionHitBox(t *testing.T) {
	if m := kind("interaction").NewState(0).Snapshot(Context{}).Metadata; m[protocol.EntityDataKeyScale] != float32(1) {
		t.Fatal(m)
	}
}

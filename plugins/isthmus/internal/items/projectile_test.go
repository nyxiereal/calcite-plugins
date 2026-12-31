package items

import (
	"encoding/binary"
	"slices"
	"testing"
)

func TestLodestoneAndChargedItem(t *testing.T) {
	c := Context{TrackLodestone: func(v Lodestone) int32 {
		if v != (Lodestone{"minecraft:the_end", -48, -60, 39}) {
			t.Fatal(v)
		}
		return 13
	}}
	view := func(name, key string, data []byte) map[string]any {
		id, _ := JavaID("minecraft:" + name)
		s := Stack{ID: id, Count: 1, Added: []Component{{Type: int32(slices.Index(table.Components, "minecraft:"+key)), Data: data}}}
		got, err := c.Bedrock(s, 1)
		if err != nil {
			t.Fatal(err)
		}
		if name == "compass" && (got.Stack.NetworkID != lodestoneID || lodestoneID == 0) {
			t.Fatal(got)
		}
		return got.Stack.NBTData
	}
	target := append([]byte{1, 17}, "minecraft:the_end"...)
	target = binary.BigEndian.AppendUint64(target, (1<<26-48)<<38|39<<12|4036)
	if h := view("compass", "lodestone_tracker", append(target, 1))["trackingHandle"]; h != int32(13) {
		t.Fatal(h)
	}
	if h := view("compass", "lodestone_tracker", []byte{0, 1})["trackingHandle"]; h != int32(0) {
		t.Fatal(h)
	}
	arrow, _ := JavaID("minecraft:arrow")
	data := append(appendVar([]byte{1}, arrow), 1, 0, 0)
	got, _ := view("crossbow", "charged_projectiles", data)["chargedItem"].(map[string]any)
	if got["Name"] != "minecraft:arrow" || got["Count"] != byte(1) {
		t.Fatal(got)
	}
}

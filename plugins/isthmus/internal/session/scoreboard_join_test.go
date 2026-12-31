package session

import (
	"strconv"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestLargeScoreboardJoin(t *testing.T) {
	d := driveSession(t, new(java.Client))
	rows, toasts, profiles, sidebar := 0, 0, 0, 0
	on(d.session, func(java.PlayerInfo) { profiles++ })
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		switch e := pk.(type) {
		case *packet.SetScore:
			for _, row := range e.Entries {
				if row.ObjectiveName == "list" && row.Score == 9001 && row.EntityUniqueID == self {
					rows++
				} else if row.ObjectiveName == "sidebar" && row.Score == 9001 && strings.Contains(row.DisplayName, "[G]§r§a.Tester") {
					sidebar++
				}
			}
		case *packet.ToastRequest:
			toasts++
		}
		return nil
	}
	for attempt := 1; attempt <= 2; attempt++ {
		d.join()
		for i := range 4096 {
			d.handle(java.PlayerInfo{UUID: d.bed.Identity.UUID, Name: ".Tester", Listed: true, Latency: int32(i)})
		}
		before := len(d.waiting)
		d.handle(java.Objective{Name: "playtime", Title: "Playtime"})
		d.handle(java.DisplayObjective{Slot: 0, Name: "playtime"})
		d.handle(java.DisplayObjective{Slot: 13, Name: "playtime"})
		for i := range 5000 {
			d.handle(java.Score{Owner: strconv.Itoa(i), Objective: "playtime", Value: int32(i)})
		}
		d.handle(java.Team{Name: "green", Color: 10, Prefix: "[G]", Players: []string{".Tester"}})
		d.handle(java.Score{Owner: ".Tester", Objective: "playtime", Value: 9001})
		d.handle(java.Tags{Tags: map[string]map[string][]int32{"minecraft:item": {"sample": {1}}}})
		d.handle(java.RecipeUpdate{Operation: java.RecipeRemove, Data: []byte{0}})
		when := int64(1)
		d.handle(java.Advancements{Reset: true, Added: []java.Advancement{{ID: "test", Display: &java.AdvancementDisplay{Title: "Test", ShowToast: true}, Requirements: [][]string{{"earned"}}}}})
		if d.err != nil || len(d.waiting) != before || len(d.inventory.ctx.ItemTags["sample"]) != 1 || !d.inventory.recipeDirty {
			t.Fatal("state was queued", d.err, len(d.waiting))
		}
		d.handle(java.Advancements{Show: true, Progress: map[string]map[string]*int64{"test": {"earned": &when}}})
		if d.err != nil || toasts != attempt-1 || profiles != (attempt-1)*4096 || d.waitingBytes == 0 {
			t.Fatal("early output", d.err, toasts, profiles)
		}
		d.spawn()
		if d.err != nil || rows != attempt || sidebar != attempt || toasts != attempt || profiles != attempt*4096 {
			t.Fatal("missing or duplicate output", d.err, rows, sidebar, toasts, profiles)
		}
		d.resetWorld(t)
	}
}

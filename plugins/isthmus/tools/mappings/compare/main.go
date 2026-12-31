// Command compare checks Java's collision volumes against Dragonfly's implemented
// Bedrock models. It runs separately so block registration cannot change the palette probe.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	df "github.com/df-mc/dragonfly/server/world"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

type neighbours map[cube.Pos]df.Block

func (n neighbours) Block(p cube.Pos) df.Block {
	if b := n[p]; b != nil {
		return b
	}
	return block.Air{}
}

// Compare the union, even if a model splits it into a different set of boxes.
func equal(a, b []world.Box) bool {
	if slices.Equal(a, b) {
		return true
	}
	var cuts [3][]float64
	for _, boxes := range [][]world.Box{a, b} {
		for _, box := range boxes {
			for i, x := range box {
				cuts[i%3] = append(cuts[i%3], x)
			}
		}
	}
	for i := range cuts {
		slices.Sort(cuts[i])
		cuts[i] = slices.Compact(cuts[i])
	}
	inside := func(boxes []world.Box, x, y, z float64) bool {
		for _, r := range boxes {
			if r[0] <= x && x < r[3] && r[1] <= y && y < r[4] && r[2] <= z && z < r[5] {
				return true
			}
		}
		return false
	}
	for _, x := range cuts[0] {
		for _, y := range cuts[1] {
			for _, z := range cuts[2] {
				if inside(a, x, y, z) != inside(b, x, y, z) {
					return false
				}
			}
		}
	}
	return true
}

func main() {
	f, err := os.Open(os.Args[1] + "/generated/reports/blocks.json")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	var blocks map[string]struct {
		States []struct {
			ID         uint32
			Properties map[string]string
		}
	}
	if err = json.NewDecoder(f).Decode(&blocks); err != nil {
		log.Fatal(err)
	}
	reg := df.DefaultBlockRegistry
	reg.Finalize()
	var out bytes.Buffer
	fmt.Fprintln(&out, "# Dragonfly 0c07324, local collision volume at 0,0,0 with connected sides backed by stone.")
	fmt.Fprintln(&out, "# Java state IDs are inclusive. Unknown means Dragonfly has no block implementation.")
	fmt.Fprintln(&out, "block\tcomparison\tjava_state_ids")
	names := make([]string, 0, len(blocks))
	for name := range blocks {
		names = append(names, name)
	}
	slices.Sort(names)
	counts := map[string]int{}
	for _, name := range names {
		var first, last uint32
		var status string
		flush := func() {
			if status == "" || status == "equal" {
				return
			}
			fmt.Fprintf(&out, "%s\t%s\t%d", strings.TrimPrefix(name, "minecraft:"), status, first)
			if last != first {
				fmt.Fprintf(&out, "-%d", last)
			}
			fmt.Fprintln(&out)
		}
		for _, s := range blocks[name].States {
			rid := world.NetworkID(s.ID)
			if world.UseBlockNetworkIDHashes {
				var ok bool
				rid, ok = reg.HashToRuntimeID(rid)
				if !ok {
					log.Fatal("unknown hash ", rid)
				}
			}
			bed, ok := reg.BlockByRuntimeID(rid)
			result := "unknown"
			if ok && reflect.TypeOf(bed).Name() != "unknownBlock" {
				if _, shulker := bed.(block.ShulkerBox); shulker {
					bed = block.NewShulkerBox()
				}
				n := neighbours{{}: bed}
				for side, pos := range map[string]cube.Pos{"west": {-1, 0, 0}, "east": {1, 0, 0}, "north": {0, 0, -1}, "south": {0, 0, 1}} {
					if v := s.Properties[side]; v == "true" || v == "low" || v == "tall" {
						n[pos] = block.Stone{}
					}
				}
				var boxes []world.Box
				for _, b := range bed.Model().BBox(cube.Pos{}, n) {
					a, c := b.Min(), b.Max()
					boxes = append(boxes, world.Box{a[0], a[1], a[2], c[0], c[1], c[2]})
				}
				result = "equal"
				if !equal(world.CollisionBoxes(s.ID, model.BlockPos{}), boxes) {
					result = "different"
				}
			}
			counts[result]++
			if status != result || last+1 != s.ID {
				flush()
				first, status = s.ID, result
			}
			last = s.ID
		}
		flush()
	}
	fmt.Println("Dragonfly collision comparison", counts)
	if err = os.WriteFile("tools/mappings/collision_differences.tsv", out.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
}

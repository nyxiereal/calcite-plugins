package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world/data"
)

type factsRow struct {
	State, Actor, Sounds, Push string
	Boxes, Outline             []data.Box
	Tools                      []float32
	Hardness                   float32
	Requires                   bool
	Horizontal, Vertical       float64
}

func intern[T any](items *[]T) func(T) uint16 {
	ids := map[string]uint16{}
	return func(x T) uint16 {
		b, err := json.Marshal(x)
		check(err)
		if id, ok := ids[string(b)]; ok {
			return id
		}
		if len(*items) > math.MaxUint16 {
			log.Fatal("table overflow")
		}
		id := uint16(len(*items))
		ids[string(b)] = id
		*items = append(*items, x)
		return id
	}
}

func facts(read func(string) []byte, states []javaState) ([]byte, []bool) {
	var interactions struct {
		Always  []string `json:"always_consumes"`
		Build   []string `json:"requires_may_build"`
		Version int      `json:"data_version"`
	}
	check(json.Unmarshal(read("interactions.json"), &interactions))
	if interactions.Version != 5141 {
		log.Fatal("wrong interaction data version")
	}
	actions := map[string]bool{}
	for _, name := range interactions.Always {
		actions[name] = false
	}
	for _, name := range interactions.Build {
		actions[name] = true
	}
	var r map[string]struct {
		Entries map[string]struct {
			ID int `json:"protocol_id"`
		}
	}
	check(json.Unmarshal(read("generated/reports/registries.json"), &r))
	types := r["minecraft:block_entity_type"].Entries
	t := data.Table{Types: make([]string, len(types)), Blocks: map[string]data.Block{}}
	for name, entry := range types {
		t.Types[entry.ID] = strings.TrimPrefix(name, "minecraft:")
	}
	blocks := r["minecraft:block"].Entries
	t.Names = make([]string, len(blocks))
	for name, entry := range blocks {
		t.Names[entry.ID] = name
	}
	dec := json.NewDecoder(bytes.NewReader(read("facts.jsonl")))
	check(dec.Decode(&t.Tools))
	soundSets := map[string]data.Sounds{"": {}}
	shape, profile, rule, actor := intern(&t.Shapes), intern(&t.Profiles), intern(&t.Rules), intern(&t.Actors)
	actor(data.Actor{})
	solid := make([]bool, len(states))
	for i, s := range states {
		var row factsRow
		check(dec.Decode(&row))
		if name, _, _ := strings.Cut(row.State, "["); name != s.Name || len(row.Tools) != len(t.Tools) {
			log.Fatalf("vanilla ID mismatch at %d: %s vs %s", i, row.State, s.Name)
		}
		snd, ok := soundSets[row.Sounds]
		if !ok {
			snd = sounds(row.Sounds, read("data/minecraft/block_sound_set/"+row.Sounds+".json"))
			soundSets[row.Sounds] = snd
		}
		build, use := actions[row.State]
		delete(actions, row.State)
		p := data.Profile{Push: row.Push, Hardness: row.Hardness, Requires: row.Requires, Rule: rule(row.Tools), Sounds: snd, Use: use, Build: build, Horizontal: row.Horizontal, Vertical: row.Vertical}
		state := data.State{BlockID: uint16(blocks[s.Name].ID), Collision: shape(row.Boxes), Outline: shape(row.Outline), Profile: profile(p)}
		solid[i] = len(row.Boxes) > 0
		name := strings.TrimPrefix(s.Name, "minecraft:")
		kind := row.Actor
		typ := -1
		if kind != "" {
			entry, ok := types["minecraft:"+kind]
			if !ok {
				log.Fatalf("unknown type %s", kind)
			}
			typ = entry.ID
		} else {
			switch {
			case strings.HasSuffix(name, "_bed") && name != "straw_bed":
				kind = "bed"
			case strings.HasPrefix(name, "potted_") || name == "flower_pot":
				kind = "flower_pot"
			case strings.HasSuffix(name, "cauldron"):
				kind = "cauldron"
			case name == "piston" || name == "sticky_piston":
				kind = "piston_arm"
			case name == "note_block" || name == "end_portal_frame":
				kind = name
			}
		}
		if kind != "" {
			props := map[string]string{}
			for _, k := range []string{"type", "facing", "rotation", "extended", "note", "powered", "copper_golem_pose", "has_book", "part", "dusted", "potent_sulfur_state", "triggered", "conditional", "orientation", "ominous", "crafting"} {
				if v, ok := s.Properties[k]; ok {
					props[k] = v
				}
			}
			state.Actor = actor(data.Actor{Type: typ, Kind: kind, Name: name, Props: props})
		}
		t.States = append(t.States, state)
		b, ok := t.Blocks[s.Name]
		if !ok {
			b.Base = uint32(i)
			b.Values = map[string]map[string]uint32{}
		}
		if s.Default {
			b.Default = uint32(i)
		}
		for k, v := range s.Properties {
			if b.Values[k] == nil {
				b.Values[k] = map[string]uint32{}
			}
			if _, ok := b.Values[k][v]; !ok {
				b.Values[k][v] = uint32(i) - b.Base
			}
		}
		t.Blocks[s.Name] = b
	}
	for i, s := range states {
		b := t.Blocks[s.Name]
		id := b.Base
		for k, v := range s.Properties {
			id += b.Values[k][v]
		}
		if id != uint32(i) {
			log.Fatalf("wrong property strides at %d", i)
		}
	}
	if len(actions) != 0 || dec.More() {
		log.Fatal("unmatched vanilla facts or interactions")
	}
	var buf bytes.Buffer
	out := gzip.NewWriter(&buf)
	check(json.NewEncoder(out).Encode(t))
	check(out.Close())
	fmt.Printf("%d shapes, %d tool rules, %d tools, %d Java actor types, %d actor templates\n", len(t.Shapes), len(t.Rules), len(t.Tools), len(t.Types), len(t.Actors))
	return buf.Bytes(), solid
}

func sounds(name string, raw []byte) data.Sounds {
	var set map[string]any
	check(json.Unmarshal(raw, &set))
	get := func(key string) string {
		v := set[key+"_sound"]
		if obj, ok := v.(map[string]any); ok {
			v = obj["sound_id"]
		}
		s, _ := v.(string)
		return s
	}
	return data.Sounds{Group: name, Place: get("place"), Break: get("break"), Step: get("step")}
}

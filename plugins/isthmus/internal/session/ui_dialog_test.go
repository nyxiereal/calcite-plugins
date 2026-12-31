package session

import (
	"strings"
	"testing"
)

func TestDialogInputs(t *testing.T) {
	u := ui{forms: forms{session: &session{}}}
	d := u.readDialog(map[string]any{
		"type": "minecraft:confirmation", "title": "Ready?", "body": map[string]any{"contents": "About"},
		"yes": map[string]any{"label": "Yes", "action": map[string]any{"type": "minecraft:dynamic/custom", "id": "server:yes"}},
		"no":  map[string]any{"label": "No"},
		"inputs": []any{
			map[string]any{"type": "boolean", "key": "accept", "on_true": "accepted"},
			map[string]any{"type": "single_option", "key": "option", "options": []any{"first", map[string]any{"id": "second", "initial": int32(1)}}},
			map[string]any{"type": "number_range", "key": "count", "start": int32(1), "end": int32(5), "step": float32(2)},
			map[string]any{"type": "text", "key": "name", "max_length": int32(3)},
		},
	}, 0)
	if d.title != "Ready?" || d.body != "About" || len(d.buttons) != 2 || d.buttons[0].value != "server:yes" || len(d.inputs) != 4 {
		t.Fatal(d)
	}
	for n, v := range []any{true, 1., 3., "abc"} {
		got, ok := d.inputs[n].value(v)
		if !ok || got.substitution != []string{"accepted", "second", "3", "abc"}[n] {
			t.Fatalf("field %d got %v", n, got)
		}
	}
	if _, ok := d.inputs[2].value(2.); ok {
		t.Fatal("step")
	}
	if _, ok := d.inputs[3].value("abcd"); ok {
		t.Fatal("length")
	}
}
func TestDialogCommand(t *testing.T) {
	args := map[string]dialogAnswer{"name": {substitution: "$(other)"}, "other": {substitution: "hello"}}
	if s := dialogCommand("say $(name) $(other)", args); s != "say $(other) hello" {
		t.Fatal(s)
	}
	for _, s := range []string{"say $(missing)", "say $(name", strings.Repeat("$(name)", 600)} {
		if dialogCommand(s, args) != "" {
			t.Fatal("bad template")
		}
	}
}

func TestDialogPayload(t *testing.T) {
	u := ui{forms: forms{session: &session{}}}
	inputs := []map[string]any{
		{"type": "boolean", "key": "accept", "on_true": "accepted", "initial": int8(1)},
		{"type": "number_range", "key": "amount", "start": int32(1), "end": int32(2), "step": float32(.25)},
		{"type": "text", "key": "name"},
	}
	values := map[string]dialogAnswer{}
	for n, v := range []any{true, 1.25, `Sam "Q"\$(amount)`} {
		i, ok := u.readInput(inputs[n])
		if !ok || n == 0 && i.field["default"] != true {
			t.Fatal(i)
		}
		answer, ok := i.value(v)
		if !ok {
			t.Fatal(v)
		}
		values[i.key] = answer
	}
	additions := map[string]any{"accept": "ignore", "extra": int32(7)}
	payload := dialogPayload(additions, values)
	if payload["accept"] != int8(1) || payload["amount"] != float32(1.25) || payload["name"] != `Sam "Q"\$(amount)` || payload["extra"] != int32(7) || additions["accept"] != "ignore" {
		t.Fatal(payload)
	}
	if command := dialogCommand(`say "$(name)" $(accept) $(amount)`, values); command != `say "Sam \"Q\"\\$(amount)" accepted 1.25` {
		t.Fatal(command)
	}
}

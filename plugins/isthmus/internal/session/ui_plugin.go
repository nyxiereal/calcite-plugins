package session

import (
	"encoding/json"
	"math"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

const formChannel = "floodgate:form"

func (u *ui) pluginForms() {
	var registered bool
	var waiting []byte
	on(u.session, func(worldReset) { waiting = nil })
	on(u.session, func(java.Reconfiguring) { registered = false })
	on(u.session, func(spawned) {
		if !registered {
			u.forward(u.java.CustomPayload("minecraft:register", []byte(formChannel)))
			registered = true
		}
		if waiting != nil {
			u.pluginForm(waiting)
			waiting = nil
		}
	})
	on(u.session, func(e java.CustomPayload) {
		if e.Config || e.Channel != formChannel || len(e.Data) > 60<<10 {
			return
		}
		if len(e.Data) == 0 {
			waiting = nil
			u.close()
			return
		}
		if !u.ready {
			waiting = e.Data
			return
		}
		u.pluginForm(e.Data)
	})
}

func (u *ui) pluginForm(data []byte) {
	// Cumulus sends the form type followed by a two-byte plugin request ID.
	kinds := [...]string{"form", "modal", "custom_form"}
	if len(data) < 4 || int(data[0]) >= len(kinds) || !utf8.Valid(data[3:]) {
		return
	}
	var form map[string]any
	if json.Unmarshal(data[3:], &form) != nil || fieldString(form, "type") != kinds[data[0]] {
		return
	}
	id := [2]byte{data[1], data[2]}
	reply := func(value any) {
		var raw []byte
		if value != nil {
			encoded, err := json.Marshal(value)
			if err != nil || len(encoded) > 32765 {
				return
			}
			raw = encoded
		}
		u.forward(u.java.CustomPayload(formChannel, append(id[:], raw...)))
	}
	cancel := func() { reply(nil) }
	title, body := fieldString(form, "title"), fieldString(form, "content")
	switch data[0] {
	case 0:
		buttons, ok := form["buttons"].([]any)
		if !ok || len(buttons) > 64 {
			return
		}
		labels := make([]string, len(buttons))
		for i, b := range buttons {
			label, ok := compound(b)["text"].(string)
			if !ok {
				return
			}
			labels[i] = label
		}
		u.simple(title, body, labels, func(i int) { reply(i) }, cancel)
	case 1:
		u.modal(title, body, fieldString(form, "button1"), fieldString(form, "button2"), func(b bool) { reply(b) }, cancel)
	case 2:
		fields, ok := form["content"].([]any)
		if !ok || len(fields) > 64 {
			return
		}
		controls := make([]formField, len(fields))
		for i, field := range fields {
			controls[i] = pluginField(compound(field))
			if controls[i] == nil {
				return
			}
		}
		u.custom(title, controls, false, func(values []any) { reply(values) }, cancel)
	}
}

func pluginField(m map[string]any) formField {
	kind := fieldString(m, "type")
	f := formField{"type": kind, "text": fieldString(m, "text")}
	switch kind {
	case "label":
	case "toggle":
		f["default"], _ = m["default"].(bool)
	case "input":
		f["placeholder"], f["default"] = fieldString(m, "placeholder"), fieldString(m, "default")
	case "dropdown", "step_slider":
		key := "options"
		if kind == "step_slider" {
			key = "steps"
		}
		options, _ := m[key].([]any)
		if len(options) == 0 || len(options) > 256 {
			return nil
		}
		labels := make([]string, len(options))
		for i, item := range options {
			label, ok := item.(string)
			if !ok {
				return nil
			}
			labels[i] = label
		}
		index, ok := formIndex(fieldNumber(m["default"], 0), len(labels))
		if !ok {
			return nil
		}
		f[key], f["default"] = labels, index
	case "slider":
		lo, hi := fieldNumber(m["min"], 0), fieldNumber(m["max"], 0)
		step, value := fieldNumber(m["step"], 1), fieldNumber(m["default"], lo)
		if hi <= lo || math.Abs(lo) > 1e8 || math.Abs(hi) > 1e8 || step <= 0 || step > hi-lo || (hi-lo)/step > 1e6 || value < lo || value > hi {
			return nil
		}
		f["min"], f["max"], f["step"], f["default"] = lo, hi, step, value
	default:
		return nil
	}
	return f
}

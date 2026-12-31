package session

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (u *ui) dialogs() {
	var waiting func()
	var play *dialogView
	on(u.session, func(worldReset) { waiting = nil; play = nil })
	on(u.session, func(spawned) {
		if play != nil {
			u.dialog(play)
			play = nil
		}
	})
	on(u.session, func(p *packet.SetLocalPlayerAsInitialised) {
		if p.EntityRuntimeID == self && waiting != nil {
			show := waiting
			waiting = nil
			show()
		}
	})
	prepare := func(show func()) {
		if !u.started {
			if u.waitingWorld() != nil {
				return
			}
			waiting = show
		} else if waiting != nil {
			waiting = show
		} else {
			show()
		}
	}
	on(u.session, func(e java.CodeOfConduct) {
		if len(e.Text) > 8192 {
			u.reason = "The server rules are too long to display."
			u.err = errors.New("oversized code of conduct")
			return
		}
		decline := func() {
			u.reason = "You must agree to the server rules to play."
			u.err = errors.New("code of conduct declined")
		}
		prepare(func() {
			u.modal("Server rules", e.Text, "Agree", "Leave", func(yes bool) {
				if yes {
					u.forward(u.java.AcceptCodeOfConduct())
				} else {
					decline()
				}
			}, decline)
		})
	})
	on(u.session, func(e java.Dialog) {
		if e.Clear {
			waiting = nil
			play = nil
			u.close()
			return
		}
		d := u.readDialog(e.Data, 0)
		if !e.Config && !u.ready {
			play = d
			return
		}
		prepare(func() { u.dialog(d) })
	})
	on(u.session, func(e java.ServerLinks) {
		labels := [...]string{"Report a bug", "Community guidelines", "Support", "Status", "Feedback", "Community", "Website", "Forums", "News", "Announcements"}
		u.links = nil
		for _, link := range e.Links[:min(len(e.Links), 64)] {
			if !text.SafeURL(link.URL) {
				continue
			}
			name := text.Clip(u.language.Plain(link.Name), 96)
			if link.Kind >= 0 && int(link.Kind) < len(labels) {
				name = labels[link.Kind]
			}
			u.links = append(u.links, name+"\n"+link.URL)
		}
	})
}

type dialogView struct {
	title, body, kind string
	buttons           []dialogButton
	inputs            []dialogInput
}
type dialogButton struct {
	label, kind, value string
	data               map[string]any
	nested             *dialogView
}
type dialogInput struct {
	field   formField
	key     string
	options []string
	limit   int
}

func compound(v any) map[string]any                 { m, _ := v.(map[string]any); return m }
func fieldString(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func dialogKind(m map[string]any) string {
	return strings.TrimPrefix(fieldString(m, "type"), "minecraft:")
}
func fieldNumber(v any, def float64) float64 {
	switch n := v.(type) {
	case int32:
		return float64(n)
	case float32:
		return float64(n)
	case float64:
		return n
	}
	return def
}

func (u *ui) readDialog(v any, depth int) *dialogView {
	m := compound(v)
	if depth >= 6 || m == nil {
		return &dialogView{title: "Dialog", body: "This dialog is unavailable."}
	}
	d := &dialogView{title: text.Clip(u.language.Plain(m["title"]), 256), kind: dialogKind(m)}
	parts, ok := m["body"].([]any)
	if !ok {
		parts = []any{m["body"]}
	}
	for _, part := range parts[:min(len(parts), 32)] {
		el := compound(part)
		value := part
		if el["contents"] != nil {
			value = el["contents"]
		} else if el["item"] != nil {
			value = compound(el["item"])["id"]
		}
		d.body = text.Clip(strings.TrimSpace(d.body+"\n"+u.language.Plain(value)), 8192)
	}
	inputs, _ := m["inputs"].([]any)
	for _, raw := range inputs[:min(len(inputs), 24)] {
		if input, ok := u.readInput(compound(raw)); ok {
			d.inputs = append(d.inputs, input)
		}
	}
	add := func(raw any) {
		button := compound(raw)
		if button == nil || len(d.buttons) >= 32 {
			return
		}
		action := compound(button["action"])
		b := dialogButton{label: text.Clip(u.language.Plain(button["label"]), 128), kind: dialogKind(action)}
		switch b.kind {
		case "show_dialog":
			b.nested = u.readDialog(action["dialog"], depth+1)
		case "custom", "dynamic/custom":
			b.value = fieldString(action, "id")
			data := compound(action["payload"])
			if b.kind == "dynamic/custom" {
				data = compound(action["additions"])
			}
			if len(data) <= 64 {
				b.data = maps.Clone(data)
			}
		case "open_url":
			b.value = fieldString(action, "url")
		case "copy_to_clipboard":
			b.value = fieldString(action, "value")
		case "dynamic/run_command":
			b.value = fieldString(action, "template")
		default:
			b.value = fieldString(action, "command")
		}
		if len(b.value) <= 4096 {
			d.buttons = append(d.buttons, b)
		}
	}
	switch d.kind {
	case "confirmation":
		add(m["yes"])
		add(m["no"])
	case "multi_action":
		buttons, _ := m["actions"].([]any)
		for _, b := range buttons[:min(len(buttons), 31)] {
			add(b)
		}
	case "dialog_list":
		list, _ := m["dialogs"].([]any)
		for _, v := range list[:min(len(list), 31)] {
			sub := u.readDialog(v, depth+1)
			d.buttons = append(d.buttons, dialogButton{label: sub.title, nested: sub})
		}
	default:
		add(m["action"])
	}
	add(m["exit_action"])
	return d
}

func (u *ui) readInput(m map[string]any) (dialogInput, bool) {
	f := formField{"text": text.Clip(u.language.Plain(m["label"]), 128)}
	i := dialogInput{field: f, key: fieldString(m, "key")}
	if !validToken(i.key) {
		return i, false
	}
	switch dialogKind(m) {
	case "boolean":
		f["type"] = "toggle"
		f["default"] = m["initial"] == int8(1) || m["initial"] == int32(1) || m["initial"] == true
		i.options = []string{cmp.Or(fieldString(m, "on_false"), "false"), cmp.Or(fieldString(m, "on_true"), "true")}
	case "single_option":
		entries, _ := m["options"].([]any)
		if len(entries) == 0 || len(entries) > 32 {
			return i, false
		}
		labels := make([]string, 0, len(entries))
		for j, entry := range entries {
			opt := compound(entry)
			id, _ := entry.(string)
			id = cmp.Or(id, fieldString(opt, "id"))
			if opt["initial"] == int8(1) || opt["initial"] == int32(1) || opt["initial"] == true {
				f["default"] = j
			}
			i.options = append(i.options, id)
			labels = append(labels, text.Clip(cmp.Or(u.language.Plain(opt["display"]), id), 96))
		}
		f["type"], f["options"] = "dropdown", labels
	case "number_range":
		lo, hi, step := fieldNumber(m["start"], 0), fieldNumber(m["end"], 0), fieldNumber(m["step"], 0)
		if step == 0 {
			step = (hi - lo) / 100
		}
		if !(lo < hi && lo >= -1e7 && hi <= 1e7 && step > 0 && step <= hi-lo && (hi-lo)/step <= 1e5) {
			return i, false
		}
		f["type"], f["min"], f["max"], f["step"] = "slider", lo, hi, step
		initial := fieldNumber(m["initial"], (hi+lo)/2)
		f["default"] = max(lo, min(hi, lo+math.Round((initial-lo)/step)*step))
	case "text":
		i.limit = max(1, min(1024, int(fieldNumber(m["max_length"], 32))))
		f["type"], f["default"], f["placeholder"] = "input", text.Clip(fieldString(m, "initial"), 1024), ""
	default:
		return i, false
	}
	return i, true
}

type dialogAnswer struct {
	tag          any
	substitution string
}

var escapeDialogText = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (i dialogInput) value(v any) (dialogAnswer, bool) {
	switch i.field["type"] {
	case "toggle":
		if v.(bool) {
			return dialogAnswer{int8(1), i.options[1]}, true
		}
		return dialogAnswer{int8(0), i.options[0]}, true
	case "dropdown":
		id := i.options[int(v.(float64))]
		return dialogAnswer{id, id}, true
	case "slider":
		n := v.(float64)
		steps := (n - i.field["min"].(float64)) / i.field["step"].(float64)
		return dialogAnswer{float32(n), strconv.FormatFloat(n, 'f', -1, 32)}, math.Abs(steps-math.Round(steps)) < 0.001
	}
	s := v.(string)
	return dialogAnswer{s, escapeDialogText.Replace(s)}, utf8.RuneCountInString(s) <= i.limit
}

func dialogPayload(additions map[string]any, values map[string]dialogAnswer) map[string]any {
	payload := make(map[string]any, len(values)+len(additions))
	maps.Copy(payload, additions)
	for key, value := range values {
		payload[key] = value.tag
	}
	return payload
}

func (u *ui) dialog(d *dialogView) {
	if d.kind == "server_links" {
		u.command("links")
		return
	}
	values := map[string]dialogAnswer{}
	choose := func() {
		labels := make([]string, len(d.buttons))
		for i, b := range d.buttons {
			labels[i] = cmp.Or(b.label, "OK")
		}
		if len(labels) == 0 {
			labels = []string{"OK"}
		}
		act := func(i int) {
			if i < len(d.buttons) {
				u.action(d.buttons[i], values)
			}
		}
		if d.kind == "confirmation" && len(labels) == 2 {
			u.modal(d.title, d.body, labels[0], labels[1], func(yes bool) {
				if yes {
					act(0)
				} else {
					act(1)
				}
			}, nil)
		} else {
			u.simple(d.title, d.body, labels, act, nil)
		}
	}
	if len(d.inputs) == 0 {
		choose()
		return
	}
	fields := []formField{{"type": "label", "text": d.body}}
	for _, input := range d.inputs {
		fields = append(fields, input.field)
	}
	u.custom(d.title, fields, false, func(response []any) {
		for n, input := range d.inputs {
			v, ok := input.value(response[n+1])
			if !ok || len(v.substitution) > 2048 {
				u.notice("Invalid dialog input.")
				return
			}
			values[input.key] = v
		}
		choose()
	}, nil)
}

func (u *ui) action(b dialogButton, values map[string]dialogAnswer) {
	if b.nested != nil {
		u.dialog(b.nested)
		return
	}
	switch b.kind {
	case "custom", "dynamic/custom":
		if b.value == "" {
			return
		}
		data := b.data
		if b.kind == "dynamic/custom" {
			data = dialogPayload(b.data, values)
		}
		u.forward(u.java.CustomClick(b.value, data))
	case "open_url":
		if text.SafeURL(b.value) {
			u.notice(b.value)
		}
	case "copy_to_clipboard", "suggest_command":
		u.notice(b.value)
	case "dynamic/run_command", "run_command":
		command := b.value
		if b.kind == "dynamic/run_command" {
			command = dialogCommand(command, values)
		}
		command = strings.TrimPrefix(command, "/")
		if command == "" || strings.IndexFunc(command, func(r rune) bool { return r == '§' || unicode.IsControl(r) }) >= 0 {
			return
		}
		u.modal("Run command?", "/"+command, "Run", "Cancel", func(yes bool) {
			if yes {
				u.forward(u.java.Command(command))
			}
		}, nil)
	}
}

// Substitute the server template once. Input containing another placeholder is literal text.
func dialogCommand(template string, values map[string]dialogAnswer) string {
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(template, "$(")
		out.WriteString(before)
		if !found {
			break
		}
		key, tail, ok := strings.Cut(rest, ")")
		answer, exists := values[key]
		value := answer.substitution
		if !ok || !exists || out.Len()+len(value) > 4096 {
			return ""
		}
		out.WriteString(value)
		template = tail
	}
	if out.Len() > 4096 {
		return ""
	}
	return out.String()
}

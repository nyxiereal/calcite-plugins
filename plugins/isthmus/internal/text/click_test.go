package text

import (
	"context"
	"testing"
)

func TestClicksNameTheCommand(t *testing.T) {
	l := For(context.Background(), "en_us")
	hover := map[string]any{"action": "show_text", "value": "Click to accept"}
	for _, c := range []struct {
		action, text, command, want string
	}{
		{"run_command", "[✔ /tpaccept]", "/tpaccept .Bot", "[✔ /tpaccept]"},
		{"run_command", "[Open the menu]", "/trigger stg_menu set 1", "[Open the menu] (/trigger stg_menu set 1)"},
		{"suggest_command", ".Bot", "/msg .Bot ", ".Bot"},
		{"copy_to_clipboard", "seed", "", "seed (Click to accept)"},
	} {
		got := l.Plain(map[string]any{"text": c.text, "hover_event": hover, "click_event": map[string]any{"action": c.action, "command": c.command}})
		if stripped := plainCodes(got); stripped != c.want {
			t.Errorf("%s: %q, want %q", c.action, stripped, c.want)
		}
	}
}

func plainCodes(s string) string {
	var out []rune
	skip := false
	for _, r := range s {
		if skip {
			skip = false
			continue
		}
		if r == '§' {
			skip = true
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

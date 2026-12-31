package text

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestComponent(t *testing.T) {
	for input, want := range map[string]string{
		`{"translate":"chat.type.text","with":[{"":"Sam"},{"color":"#ff5555","bold":1,"text":"hi"}]}`:                              "<Sam> §chi",
		`{"translate":"custom","with":["one","two"],"fallback":"%2$s %1$s"}`:                                                       "two one",
		`{"translate":"custom","with":["one","two"]}`:                                                                              "Custom one two",
		`{"text":"site","click_event":{"action":"open_url","url":"https://example.org"}}`:                                          "site§b (https://example.org)",
		`{"text":"help","click_event":{"action":"run_command","command":"/op"},"hover_event":{"action":"show_text","value":"hi"}}`: "help§7 (hi)",
		`{"color":"green","bold":true,"text":"a","extra":[{"text":"b","bold":false}]}`:                                             "§a§la§r§ab",
	} {
		var v any
		if err := json.Unmarshal([]byte(input), &v); err != nil {
			t.Fatal(err)
		}
		if got := (Language{}).Plain(v); got != want {
			t.Errorf("%s got %q want %q", input, got, want)
		}
	}
	p := (Language{}).Message(map[string]any{"translate": "multiplayer.player.joined", "with": []any{"Sam"}})
	if !p.NeedsTranslation || p.Message != "%multiplayer.player.joined" || p.Parameters[0] != "Sam" {
		t.Fatal(p)
	}
	if SafeURL("javascript:alert(1)") || SafeURL("https://a@b") || SafeURL("https://a\nb") {
		t.Fatal("unsafe link")
	}
}
func FuzzComponent(f *testing.F) {
	f.Add(`{"translate":"test","fallback":"%2$s %%","with":["a","b"]}`)
	f.Add(strings.Repeat("£", 9000))
	f.Fuzz(func(t *testing.T, s string) {
		var v any
		if json.Unmarshal([]byte(s), &v) != nil {
			v = s
		}
		p := (Language{}).Message(v)
		if !utf8.ValidString(p.Message) || len(p.Message) > 16384 || len(p.Parameters) > 4 {
			t.Fatal("invalid message")
		}
	})
}

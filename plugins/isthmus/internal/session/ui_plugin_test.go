package session

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestPluginForms(t *testing.T) {
	for _, test := range []struct {
		kind  byte
		body  string
		valid bool
	}{
		{0, `{"type":"form","buttons":[{"text":"Test"}]}`, true},
		{2, `{"type":"custom_form","content":[{"type":"step_slider","steps":["one","two"]},{"type":"slider","min":-2,"max":5}]}`, true},
		{2, `{"type":"custom_form","content":[{"type":"dropdown","options":[1]}]}`, false},
		{2, `{"type":"custom_form","content":[{"type":"slider","max":3,"step":0}]}`, false},
		{1, `{"type":"form","buttons":[]}`, false},
		{255, "{}", false},
	} {
		rules := bedrockRules{t: t}
		u := ui{forms: forms{session: &session{writePacket: rules.write}}}
		u.pluginForm(append([]byte{test.kind, 1, 2}, test.body...))
		if (u.active.id != 0) != test.valid {
			t.Fatal(test)
		}
		if test.valid {
			u.response(&packet.ModalFormResponse{FormID: u.active.id + 1})
			if u.active.id == 0 {
				t.Fatal("unmatched response closed form")
			}
		}
	}
}

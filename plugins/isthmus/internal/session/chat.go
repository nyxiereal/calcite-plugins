package session

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type chat struct {
	*session
	limit *rate.Limiter
}

func init() {
	register(func(s *session) {
		c := chat{s, rate.NewLimiter(3, 8)}
		on(s, func(p *packet.Text) {
			if p.TextType == packet.TextTypeChat {
				c.input(p.Message, strings.HasPrefix(p.Message, "/"))
			}
		})
		on(s, func(p *packet.CommandRequest) { c.input(p.CommandLine, true) })
		on(s, func(e java.Chat) {
			v := chatComponent(e)
			if e.Overlay {
				s.send(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: s.language.Plain(v)})
				return
			}
			if p := s.language.Message(v); p.Message != "" {
				s.send(p)
			}
		})
	})
}

func (c chat) input(text string, command bool) {
	if !c.limit.Allow() || !utf8.ValidString(text) || strings.TrimSpace(strings.TrimPrefix(text, "/")) == "" || strings.IndexFunc(text, func(r rune) bool { return r == '§' || unicode.IsControl(r) }) != -1 {
		return
	}
	if command {
		if len(text) <= 4096 {
			parts := strings.Fields(strings.TrimPrefix(text, "/"))
			if len(parts) > 0 && strings.EqualFold(parts[0], "isthmus") {
				c.dispatch(localCommand(strings.ToLower(strings.Join(parts[1:], " "))))
				return
			}
			c.forward(c.java.Command(text))
		}
		return
	}
	units := 0
	for _, r := range text {
		units++
		if r > 0xffff {
			units++
		}
	}
	if units <= 256 {
		c.forward(c.java.Chat(text))
	}
}

func chatComponent(e java.Chat) any {
	body := e.Component
	if body == nil {
		body = e.Text
	}
	sender := e.SenderComponent
	if sender == nil {
		if e.Sender == "" {
			return body
		}
		sender = e.Sender
	}
	args := []any{sender, body}
	key := "chat.type.text"
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "say_command":
		key = "chat.type.announcement"
	case "emote_command":
		key = "chat.type.emote"
	case "msg_command_incoming":
		key = "commands.message.display.incoming"
	case "msg_command_outgoing":
		key = "commands.message.display.outgoing"
		args[0] = e.Target
	case "team_msg_command_incoming", "team_msg_command_outgoing":
		key = "chat.type.team.text"
		if strings.HasSuffix(e.Type, "outgoing") {
			key = "chat.type.team.sent"
		}
		args = []any{e.Target, sender, body}
	}
	return map[string]any{"translate": key, "with": args}
}

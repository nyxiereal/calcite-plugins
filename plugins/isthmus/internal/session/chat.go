package session

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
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
			if p := sleepProgress(v, s.language.Plain); p != nil {
				s.send(p)
			}
			if e.Overlay {
				s.dispatch(java.Title{Action: "actionbar", Text: v})
				return
			}
			// Bedrock already reports a bed spawn. Respawn anchors use the same Java key.
			if m, ok := v.(map[string]any); ok && s.pendingBed != nil && m["translate"] == "block.minecraft.set_spawn" && m["extra"] == nil {
				return
			}
			if p := s.language.Message(v); p.Message != "" {
				s.send(p)
			}
		})
	})
}

// squeeze drops spare spaces outside quotes. A phone keyboard adds one after each word it completes, and Java takes
// a space at the end for the start of another argument.
func squeeze(s string) string {
	var out strings.Builder
	var quote rune
	space, escaped := false, false
	for _, r := range s {
		if quote == 0 && r == ' ' {
			space = true
			continue
		}
		if space && out.Len() > 0 && out.String() != "/" {
			out.WriteByte(' ')
		}
		space = false
		switch {
		case escaped:
			escaped = false
		case quote != 0 && r == '\\':
			escaped = true
		case r == quote:
			quote = 0
		case quote == 0 && r == '"':
			quote = r
		}
		out.WriteRune(r)
	}
	return out.String()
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
			c.forward(c.java.Command(squeeze(text)))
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

func sleepProgress(v any, plain func(any) string) *packet.LevelEventGeneric {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	sleeping, total := 1, 1
	switch m["translate"] {
	case "sleep.players_sleeping":
		args, _ := m["with"].([]any)
		if len(args) != 2 {
			return nil
		}
		a, errA := strconv.ParseInt(plain(args[0]), 10, 32)
		b, errB := strconv.ParseInt(plain(args[1]), 10, 32)
		if errA != nil || errB != nil || a < 0 || b <= 0 {
			return nil
		}
		sleeping, total = int(a), int(b)
	case "sleep.skipping_night":
	default:
		return nil
	}
	data, err := nbt.MarshalEncoding(map[string]any{"ableToSleep": int32(total), "overworldPlayerCount": int32(total), "sleepingPlayerCount": int32(sleeping)}, nbt.NetworkLittleEndian)
	if err != nil || len(data) < 3 {
		return nil
	}
	return &packet.LevelEventGeneric{EventID: packet.LevelEventSleepingPlayers, SerialisedEventData: data[2 : len(data)-1]}
}

// Package text renders Java components on Bedrock's chat and plain-text surfaces.
package text

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Keep clipping on a UTF-8 boundary even for short scoreboard lines.
func Clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = strings.Clone(strings.TrimSuffix(s[:n], "§"))
	}
	return strings.ToValidUTF8(s, "?")
}

var patterns = map[string]string{
	"gui.ok": "OK", "gui.cancel": "Cancel", "gui.yes": "Yes", "gui.no": "No",
	"commands.list.players": "%s/%s online: %s", "commands.list.nameAndId": "%s (%s)",
	"chat.type.text.narrate": "%s: %s", "chat.type.announcement.narrate": "%s: %s",
	"chat.type.text": "<%s> %s", "chat.type.announcement": "[%s] %s",
	"chat.type.emote": "* %s %s", "chat.type.admin": "[%s: %s]",
	"chat.type.team.text": "%s <%s> %s", "chat.type.team.sent": "→ %s <%s> %s",
	"commands.message.display.incoming": "%s whispers to you: %s",
	"commands.message.display.outgoing": "You whisper to %s: %s",
	"multiplayer.player.joined":         "%s joined the game", "multiplayer.player.left": "%s left the game",
	"chat.type.advancement.task": "%s earned %s", "chat.type.advancement.goal": "%s achieved %s",
	"chat.type.advancement.challenge": "%s completed %s",
	"advancements.toast.task":         "Advancement earned", "advancements.toast.goal": "Goal reached", "advancements.toast.challenge": "Challenge completed",
	"gameMode.changed": "Game mode changed to %s", "gameMode.survival": "Survival", "gameMode.creative": "Creative",
	"gameMode.adventure": "Adventure", "gameMode.spectator": "Spectator", "gameMode.hardcore": "Hardcore",
	"commands.gamemode.success.self": "You switched to %s", "commands.gamemode.success.other": "%s switched to %s",
	"commands.give.success.single": "Gave %s × %s to %s", "commands.give.success.multiple": "Gave %s × %s to %s players",
	"commands.time.set": "Set the time to %s", "commands.generic.failed": "Command failed",
	"command.unknown.command": "Unknown command", "command.unknown.argument": "Unknown argument",
	"argument.entity.notfound.player": "No matching player", "argument.entity.notfound.entity": "No matching entity",
	"sleep.players_sleeping": "%s of %s players are sleeping", "sleep.skipping_night": "Skipping the night",
	"sleep.not_possible": "You can't sleep here", "block.minecraft.bed.no_sleep": "You can only sleep at night or during a storm",
	"block.minecraft.bed.not_safe": "There are monsters nearby", "block.minecraft.bed.too_far_away": "Move closer to the bed",
	"block.minecraft.bed.occupied": "Someone is sleeping here", "block.minecraft.bed.obstructed": "The bed is blocked",
	"block.minecraft.set_spawn": "Respawn point saved", "block.minecraft.spawn.not_valid": "Your respawn point is unavailable",
	"death.attack.generic": "%s died", "death.attack.player": "%s was killed by %s", "death.attack.mob": "%s was killed by %s",
	"death.attack.arrow": "%s was shot by %s", "death.attack.drown": "%s drowned", "death.attack.fall": "%s fell to their death",
	"death.fell.accident.generic": "%s fell to their death", "death.attack.lava": "%s died in lava", "death.attack.inFire": "%s burned",
	"death.attack.onFire": "%s burned", "death.attack.outOfWorld": "%s fell into the void", "death.attack.explosion": "%s died in an explosion",
	"death.attack.starve": "%s starved", "death.attack.inWall": "%s suffocated", "death.attack.magic": "%s was killed by magic",
	"death.attack.wither": "%s withered", "death.attack.cactus": "%s died on a cactus",
}

// Bedrock resolves these keys in the active client language, including resource pack overrides.
var bedrock = map[string]string{
	"multiplayer.player.joined": "multiplayer.player.joined", "multiplayer.player.left": "multiplayer.player.left",
	"block.minecraft.bed.too_far_away": "tile.bed.tooFar", "block.minecraft.bed.obstructed": "tile.bed.obstructed",
	"block.minecraft.bed.occupied": "tile.bed.occupied", "block.minecraft.bed.no_sleep": "tile.bed.noSleep",
	"block.minecraft.set_spawn": "tile.bed.respawnSet", "block.minecraft.spawn.not_valid": "tile.bed.notValid",
	"sleep.skipping_night": "multiplayer.playersSkippingNight",
}

func (l Language) Message(v any) *packet.Text {
	m, _ := v.(map[string]any)
	key, _ := m["translate"].(string)
	args, _ := m["with"].([]any)
	k := bedrock[key]
	switch key {
	case "death.attack.generic", "death.attack.drown", "death.attack.fall", "death.attack.lava", "death.attack.inFire", "death.attack.onFire", "death.attack.outOfWorld", "death.attack.player", "death.attack.mob", "death.attack.arrow", "death.attack.explosion", "death.attack.starve", "death.attack.inWall", "death.attack.magic", "death.attack.wither", "death.attack.cactus":
		k = key
	}
	if k != "" && l.local.table()[key] == "" && len(args) <= 4 && m["extra"] == nil && m["click_event"] == nil && m["hover_event"] == nil {
		style := map[string]any{"text": "%" + k, "color": m["color"], "bold": m["bold"], "italic": m["italic"]}
		p := &packet.Text{TextType: packet.TextTypeTranslation, NeedsTranslation: true, Message: l.Plain(style)}
		for _, arg := range args {
			// Bedrock expands translation keys inside parameters, including custom names.
			value := l.Plain(arg)
			if strings.Contains(value, "%") {
				return &packet.Text{TextType: packet.TextTypeRaw, Message: l.Plain(v)}
			}
			p.Parameters = append(p.Parameters, Clip(value, 2048))
		}
		return p
	}
	return &packet.Text{TextType: packet.TextTypeRaw, Message: l.Plain(v)}
}

func (d *dictionary) table() map[string]string {
	if d != nil {
		if t := d.data.Load(); t != nil {
			return *t
		}
	}
	return nil
}

type tables struct{ local, english map[string]string }

func (l Language) Plain(v any) string {
	if s, ok := v.(string); ok {
		return Clip(s, 16384)
	}
	budget := 4096
	t := tables{l.local.table(), l.english.table()}
	return Clip(items.Context{Translations: t.local}.Text(t.normalize(v, 0, &budget)), 16384)
}

func (t tables) normalize(v any, depth int, budget *int) any {
	if depth >= 32 || *budget <= 0 || v == nil {
		return nil
	}
	*budget--
	next := func(v any) any { return t.normalize(v, depth+1, budget) }
	switch x := v.(type) {
	case []any:
		a := make([]any, 0, min(len(x), *budget))
		for _, item := range x {
			if *budget <= 0 {
				break
			}
			a = append(a, next(item))
		}
		return a
	case map[string]any:
		// Heterogeneous NBT lists wrap scalars in compounds with an empty key.
		if inner, ok := x[""]; ok {
			return next(inner)
		}
		m := make(map[string]any, 8)
		for _, k := range []string{"color", "bold", "obfuscated", "italic"} {
			if value, ok := x[k]; ok {
				m[k] = value
			}
		}
		key, _ := x["translate"].(string)
		if key == "" {
			key, _ = x["keybind"].(string)
		}
		if key == "" {
			m["text"] = next(x["text"])
		} else {
			key = Clip(key, 512)
			args, _ := next(x["with"]).([]any)
			fallback, _ := x["fallback"].(string)
			if fallback == key {
				fallback = ""
			}
			pattern, ok := t.local[key]
			if !ok {
				pattern, ok = t.english[key]
			}
			if !ok {
				pattern = cmp.Or(patterns[key], fallback)
			}
			switch {
			case pattern != "":
				m["translate"], m["with"], m["fallback"] = key, args, pattern
			case ok:
				// Some vanilla labels intentionally expand to an empty string.
				m["text"] = ""
			default:
				parts := []any{readable(key)}
				for _, a := range args {
					parts = append(parts, " ", a)
				}
				m["text"] = parts
			}
		}
		extra, _ := next(x["extra"]).([]any)
		click, _ := x["click_event"].(map[string]any)
		hover, _ := x["hover_event"].(map[string]any)
		// Keep the destination visible. Never execute commands embedded in chat.
		if link, _ := click["url"].(string); click["action"] == "open_url" && link != x["text"] && SafeURL(link) {
			extra = append(extra, map[string]any{"text": " (" + link + ")", "color": "aqua"})
		}
		// Bedrock chat can't be clicked. Name the command to type instead of a hint to click.
		command, _ := click["command"].(string)
		switch click["action"] {
		case "run_command":
			name, _, _ := strings.Cut(strings.TrimPrefix(command, "/"), " ")
			if name != "" && !strings.Contains(fmt.Sprint(m["text"], extra), "/"+name) {
				extra = append(extra, map[string]any{"text": " (/" + Clip(strings.TrimPrefix(command, "/"), 128) + ")", "color": "gray"})
			}
			hover = nil
		case "suggest_command":
			hover = nil
		}
		if hover["action"] == "show_text" && depth < 4 {
			if h := next(hover["value"]); h != nil {
				extra = append(extra, map[string]any{"text": []any{" (", h, ")"}, "color": "gray"})
			}
		}
		m["extra"] = extra
		return m
	}
	return v
}

func SafeURL(s string) bool {
	if len(s) > 2048 || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || r == '§' }) >= 0 {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.User == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}

// Keep useful words when a plugin sends a key without its resource pack.
func readable(key string) string {
	if strings.HasPrefix(key, "advancements.") {
		key = strings.TrimSuffix(strings.TrimSuffix(key, ".title"), ".description")
		key = key[strings.LastIndexByte(key, '.')+1:]
	}
	if _, name, ok := strings.Cut(key, ".minecraft."); ok {
		key = name
	}
	var out strings.Builder
	space, lower := false, false
	for _, r := range key {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			space = true
			continue
		}
		if out.Len() == 0 {
			r = unicode.ToUpper(r)
		} else if space || lower && unicode.IsUpper(r) {
			out.WriteByte(' ')
		}
		lower = unicode.IsLower(r)
		out.WriteRune(r)
		space = false
	}
	return cmp.Or(out.String(), "Unknown")
}

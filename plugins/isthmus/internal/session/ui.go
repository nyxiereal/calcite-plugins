package session

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type localCommand string
type tabPlayer struct {
	name           string
	order, latency int32
}
type ui struct {
	charge attackIndicator
	forms
	coords, reduced, toasts, credits bool
	peaceful                         bool
	settingsAt                       time.Time
	latency
	connection      connectionTest
	statsRequested  time.Time
	players         map[uuid.UUID]tabPlayer
	header, footer  string
	advancements    map[string]*advancement
	advancementTab  string
	advancementForm uint32
	links           []string
}

func init() {
	register(func(s *session) {
		u := &ui{forms: forms{session: s}, toasts: true, coords: true, players: map[uuid.UUID]tabPlayer{}, advancements: map[string]*advancement{}}
		u.installIndicator()
		u.installSettings()
		u.forms.listen()
		u.pluginForms()
		u.dialogs()
		on(s, func(e java.Joined) { u.reduced = e.ReducedDebug })
		on(s, func(e java.EntityEvent) {
			if e.EntityID == s.joined.EntityID && (e.Event == 22 || e.Event == 23) {
				u.reduced = e.Event == 22
				u.coordinates()
			}
		})
		on(s, u.openBook)
		on(s, u.command)
		on(s, u.statistics)
		on(s, u.advancementUpdate)
		on(s, u.showToast)
		on(s, u.selectAdvancementTab)
		on(s, func(e java.GameRules) {
			var rules []p.GameRule
			for name, value := range e.Values {
				v, err := strconv.ParseBool(value)
				if err != nil {
					continue
				}
				switch strings.TrimPrefix(name, "minecraft:") {
				case "reduced_debug_info", "reducedDebugInfo":
					u.reduced = v
					u.coordinates()
				case "immediate_respawn", "doImmediateRespawn":
					rules = append(rules, p.GameRule{Name: "doimmediaterespawn", Value: v})
				case "locator_bar", "locatorBar":
					rules = append(rules, p.GameRule{Name: "locatorbar", Value: v})
				case "show_death_messages", "showDeathMessages":
					rules = append(rules, p.GameRule{Name: "showdeathmessages", Value: v})
				}
			}
			if len(rules) > 0 {
				s.send(&packet.GameRulesChanged{GameRules: rules})
			}
		})
		on(s, func(e java.TabList) {
			u.header = text.Clip(s.language.Plain(e.Header), 1024)
			u.footer = text.Clip(s.language.Plain(e.Footer), 1024)
		})
		on(s, func(e java.PlayerInfo) {
			if !e.Listed {
				delete(u.players, e.UUID)
				return
			}
			u.players[e.UUID] = tabPlayer{text.Clip(cmp.Or(e.DisplayName, e.Name), 128), e.ListOrder, e.Latency}
		})
		on(s, func(e java.PlayerRemove) { delete(u.players, e.UUID) })
		u.installLatency()
		u.installDiagnostics()
		on(s, func(java.Credits) {
			if !u.credits {
				u.credits = true
				s.send(&packet.ShowCredits{PlayerRuntimeID: self, StatusType: packet.ShowCreditsStatusStart})
			}
		})
		on(s, func(r *packet.ShowCredits) {
			if u.credits && r.StatusType == packet.ShowCreditsStatusEnd && r.PlayerRuntimeID == self {
				u.credits = false
				s.forward(s.java.Respawn())
			}
		})
		on(s, func(worldReset) {
			u.close()
			u.advancementForm = 0
			u.credits = false
			u.statsRequested = time.Time{}
		})
		on(s, func(java.Reconfiguring) {
			clear(u.players)
			clear(u.advancements)
			u.advancementTab = ""
			u.header, u.footer = "", ""
			u.links = nil
			u.reduced = false
		})
		on(s, func(spawned) { u.coordinates() })
	})
}
func (u *ui) notice(s string) {
	if s != "" {
		u.send(&packet.Text{TextType: packet.TextTypeRaw, Message: s})
	}
}

func (u *ui) command(cmd localCommand) {
	if slices.Contains(adminCommands, string(cmd)) {
		if u.permissions.level < 2 {
			u.notice("Only server operators can use this command.")
			return
		}
		u.admin(cmd)
		return
	}
	switch cmd {
	case "settings":
		u.preferences(false)
	case "statistics", "stats":
		u.statsRequested = time.Now()
		u.forward(u.java.RequestStatistics())
	case "advancements":
		u.showAdvancements()
	case "offhand":
		u.forward(u.java.Dig(java.SwapHands, model.BlockPos{}, 0, 0))
	case "ping":
		u.ping = u.probe()
	case "players":
		players := make([]tabPlayer, 0, len(u.players))
		for _, player := range u.players {
			players = append(players, player)
		}
		slices.SortFunc(players, func(a, b tabPlayer) int {
			return cmp.Or(cmp.Compare(b.order, a.order), strings.Compare(a.name, b.name))
		})
		lines := make([]string, len(players))
		for i, player := range players {
			lines[i] = fmt.Sprintf("%s§r  %d ms", player.name, player.latency)
		}
		u.page("Players", u.header, u.footer, lines, 0)
	case "links":
		u.page("Server links", "", "", u.links, 0)
	default:
		actions := localCommands
		if u.permissions.level >= 2 {
			actions = slices.Concat(localCommands, adminCommands)
		}
		u.simple("Isthmus", "", actions, func(i int) { u.command(localCommand(actions[i])) }, nil)
	}
}

func (u *ui) coordinates() {
	u.send(&packet.GameRulesChanged{GameRules: []p.GameRule{{Name: "showcoordinates", Value: u.coords && !u.reduced}}})
}

func (u *ui) installSettings() {
	s := u.session
	settingsLimit := rate.NewLimiter(1, 1)
	on(s, func(e java.Difficulty) {
		u.peaceful = e.Level == 0
		// Peaceful lets a full Bedrock player eat, which Java refuses.
		s.send(&packet.SetDifficulty{Difficulty: max(1, uint32(e.Level))})
	})
	restore := func() {
		if u.peaceful && (u.settings.id != 0 || !u.settingsAt.IsZero()) {
			s.send(&packet.SetDifficulty{Difficulty: 1})
		}
		u.settings = pendingForm{}
		u.settingsAt = time.Time{}
	}
	on(s, func(worldReset) { restore() })
	on(s, func(*packet.ServerSettingsRequest) {
		if u.settingsAt.IsZero() && settingsLimit.Allow() {
			u.close()
			u.settings = pendingForm{}
			if u.peaceful {
				s.send(&packet.SetDifficulty{Difficulty: 0})
			}
			// MCPE-94012 drops the response if it arrives before the settings screen is ready.
			u.settingsAt = time.Now().Add(time.Second)
		}
	})
	on(s, func(tick) {
		if u.settings.id != 0 && time.Now().After(u.settings.until) {
			restore()
		}
		if !u.settingsAt.IsZero() && !time.Now().Before(u.settingsAt) {
			u.settingsAt = time.Time{}
			u.preferences(true)
		}
	})
	on(s, func(r *packet.ModalFormResponse) {
		if u.peaceful && r.FormID != 0 && r.FormID == u.settings.id {
			s.send(&packet.SetDifficulty{Difficulty: 1})
		}
	})
}

func (u *ui) preferences(settings bool) {
	fields := []formField{{"type": "toggle", "text": "Show advancement notifications", "default": u.toasts}}
	if u.reduced {
		fields = append(fields, formField{"type": "label", "text": "The server hides coordinates."})
	} else {
		fields = append(fields, formField{"type": "toggle", "text": "Show coordinates", "default": u.coords})
	}
	fields = append(fields, formField{"type": "dropdown", "text": "Attack indicator", "options": []string{"Crosshair", "Action bar", "Off"}, "default": u.charge.mode})
	u.custom("Isthmus settings", fields, settings, func(v []any) {
		u.toasts = v[0].(bool)
		u.clearIndicator()
		u.charge.mode = int(v[2].(float64))
		if value, ok := v[1].(bool); ok {
			u.coords = value
			u.coordinates()
		}
	}, nil)
}

func (u *ui) page(title, header, footer string, lines []string, start int) {
	end := min(start+12, len(lines))
	body := strings.TrimSpace(header + "\n" + strings.Join(lines[start:end], "\n") + "\n" + footer)
	if body == "" {
		body = "No entries yet."
	}
	labels := []string{"Close"}
	if start > 0 {
		labels = append(labels, "Previous")
	}
	if end < len(lines) {
		labels = append(labels, "Next")
	}
	u.simple(title, body, labels, func(i int) {
		switch labels[i] {
		case "Previous":
			u.page(title, header, footer, lines, start-12)
		case "Next":
			u.page(title, header, footer, lines, end)
		}
	}, nil)
}

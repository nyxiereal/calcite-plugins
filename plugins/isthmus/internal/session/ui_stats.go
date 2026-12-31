package session

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var statGroups = []string{"Mined", "Crafted", "Used", "Broken", "Picked up", "Dropped", "Killed", "Killed by", "General"}
var customStats = strings.Fields(`leave_game play_time total_world_time time_since_death time_since_rest sneak_time walk_one_cm crouch_one_cm sprint_one_cm walk_on_water_one_cm fall_one_cm climb_one_cm fly_one_cm walk_under_water_one_cm minecart_one_cm boat_one_cm pig_one_cm happy_ghast_one_cm horse_one_cm aviate_one_cm swim_one_cm strider_one_cm nautilus_one_cm jump drop damage_dealt damage_dealt_absorbed damage_dealt_resisted damage_taken damage_blocked_by_shield damage_absorbed damage_resisted deaths mob_kills animals_bred player_kills fish_caught talked_to_villager traded_with_villager eat_cake_slice fill_cauldron use_cauldron clean_armor clean_banner clean_shulker_box interact_with_brewingstand interact_with_beacon inspect_dropper inspect_hopper inspect_dispenser play_noteblock tune_noteblock pot_flower trigger_trapped_chest open_enderchest enchant_item play_record interact_with_furnace interact_with_crafting_table open_chest sleep_in_bed sleep_in_straw_bed open_shulker_box open_barrel interact_with_blast_furnace interact_with_smoker interact_with_lectern interact_with_campfire interact_with_cartography_table interact_with_loom interact_with_stonecutter bell_ring raid_trigger raid_win interact_with_anvil interact_with_grindstone target_hit interact_with_smithing_table`)

var blockNames = sync.OnceValue(func() map[int32]string {
	names := map[int32]string{}
	for id := uint32(0); ; id++ {
		info := world.Info(id)
		if info.Name == "" {
			break
		}
		names[info.BlockID] = info.Name
	}
	return names
})

func statName(kind, id int32) string {
	var name string
	switch kind {
	case 0:
		name = blockNames()[id]
	case 6, 7:
		if e, ok := entity.Lookup(id); ok {
			name = e.Java
		}
	case 8:
		if id >= 0 && int(id) < len(customStats) {
			name = customStats[id]
		}
	default:
		name = items.JavaName(id)
	}
	if name == "" {
		return fmt.Sprintf("#%d", id)
	}
	return strings.ReplaceAll(strings.TrimPrefix(name, "minecraft:"), "_", " ")
}

func (u *ui) statistics(e java.Statistics) {
	if time.Since(u.statsRequested) > 15*time.Second {
		return
	}
	u.statsRequested = time.Time{}
	groups := make([][]string, len(statGroups))
	for _, st := range e.Stats {
		if st.Kind < 0 || int(st.Kind) >= len(groups) || len(groups[st.Kind]) >= 2048 || st.Count == 0 {
			continue
		}
		name := statName(st.Kind, st.ID)
		value := fmt.Sprint(st.Count)
		if st.Kind == 8 {
			if strings.HasSuffix(name, " cm") {
				name = strings.TrimSuffix(name, " cm")
				value = fmt.Sprintf("%.2f m", float64(st.Count)/100)
			}
			if st.ID >= 1 && st.ID <= 5 {
				value = (time.Duration(st.Count) * time.Second / 20).Round(time.Second).String()
			}
		}
		groups[st.Kind] = append(groups[st.Kind], name+"  §a"+value+"§r")
	}
	u.simple("Statistics", "", statGroups, func(i int) {
		lines := groups[i]
		slices.Sort(lines)
		u.page(statGroups[i], "", "", lines, 0)
	}, nil)
}

// Vanilla sends the advancement list during login, often before the locale arrives.
type advancementLabel struct{ key, value string }

func (u *ui) label(v any, limit int) advancementLabel {
	if m, ok := v.(map[string]any); ok && len(m) == 1 {
		if key, _ := m["translate"].(string); key != "" && len(key) <= 256 {
			return advancementLabel{key: strings.Clone(key)}
		}
	}
	return advancementLabel{value: text.Clip(u.language.Plain(v), limit)}
}

func (l advancementLabel) render(lang text.Language, limit int) string {
	if l.key != "" {
		return text.Clip(lang.Plain(map[string]any{"translate": l.key}), limit)
	}
	return l.value
}

type advancement struct {
	parent             string
	title, description advancementLabel
	frame              int32
	requirements       [][]string
	progress           int
	hidden, toast      bool
}

func (a *advancement) done() bool { return a.progress > 0 && a.progress == len(a.requirements) }
func (a *advancement) update(criteria map[string]*int64) bool {
	before := a.done()
	a.progress = 0
	for _, group := range a.requirements {
		for _, k := range group {
			if criteria[k] != nil {
				a.progress++
				break
			}
		}
	}
	return !before && a.done()
}

type advancementToast struct {
	key   string
	title advancementLabel
}

func (u *ui) showToast(e advancementToast) {
	u.send(&packet.ToastRequest{Title: u.language.Plain(map[string]any{"translate": e.key}), Message: e.title.render(u.language, 128)})
}

func (u *ui) advancementUpdate(e java.Advancements) {
	if e.Reset {
		u.advancementTab = ""
		clear(u.advancements)
	}
	for _, id := range e.Removed {
		delete(u.advancements, id)
	}
	for _, entry := range e.Added {
		d := entry.Display
		if d == nil || entry.ID == "" || len(entry.Parent) > 256 || len(entry.ID) > 256 || len(entry.Requirements) > 128 || len(u.advancements) >= 1024 {
			continue
		}
		a := &advancement{parent: entry.Parent, title: u.label(d.Title, 128), description: u.label(d.Description, 256), toast: d.ShowToast, hidden: d.Hidden, frame: d.Frame}
		budget := 2048
		for _, group := range entry.Requirements {
			budget -= 8
			for _, k := range group {
				budget -= len(k) + 8
			}
			if budget < 0 {
				break
			}
			a.requirements = append(a.requirements, slices.Clone(group))
		}
		if budget >= 0 {
			u.advancements[entry.ID] = a
		}
	}
	left := 8
	for id, criteria := range e.Progress {
		if a := u.advancements[id]; a != nil && a.update(criteria) && a.toast && u.toasts && !e.Reset && e.Show && left > 0 {
			left--
			key := "advancements.toast.task"
			switch a.frame {
			case 1:
				key = "advancements.toast.challenge"
			case 2:
				key = "advancements.toast.goal"
			}
			u.handle(advancementToast{key, a.title})
		}
	}
}

func (a *advancement) visible() bool { return a != nil && (!a.hidden || a.done()) }

func (u *ui) selectAdvancementTab(tab java.AdvancementTab) {
	root := tab.ID
	if a := u.advancements[root]; !a.visible() || a.parent != "" {
		root = ""
	}
	if root == u.advancementTab {
		return
	}
	u.advancementTab = root
	if u.advancementForm != 0 && u.active.id == u.advancementForm {
		u.advancementList(root, 0)
	}
}

func (u *ui) showAdvancements() {
	root := u.advancementTab
	if !u.advancements[root].visible() || u.advancements[root].parent != "" {
		root = ""
	}
	u.advancementList(root, 0)
}

func (u *ui) chooseTab(root string) {
	if root != "" || u.advancementTab != "" {
		u.forward(u.java.AdvancementTab(root))
	}
	u.advancementTab = root
	u.advancementList(root, 0)
}

type advancementChoice struct{ id, title string }

func (u *ui) choices(root string) []advancementChoice {
	var choices []advancementChoice
	for id, a := range u.advancements {
		if !a.visible() || (a.parent == "") != (root == "") {
			continue
		}
		// A data pack can send missing parents, cycles or very long chains.
		parent := a.parent
		for depth := 0; parent != root && parent != "" && depth < 64; depth++ {
			p := u.advancements[parent]
			if p == nil {
				break
			}
			parent = p.parent
		}
		if parent != root {
			continue
		}
		title := a.title.render(u.language, 128)
		if root != "" {
			title += fmt.Sprintf(" §7%d/%d", a.progress, len(a.requirements))
			if a.done() {
				title = "§a" + title
			}
		}
		choices = append(choices, advancementChoice{id, title})
	}
	slices.SortFunc(choices, func(a, b advancementChoice) int {
		if a.title != b.title {
			return strings.Compare(a.title, b.title)
		}
		return strings.Compare(a.id, b.id)
	})
	return choices
}

func (u *ui) advancementList(root string, start int) {
	title, body := "Advancements", ""
	if root != "" {
		a := u.advancements[root]
		if !a.visible() {
			u.chooseTab("")
			return
		}
		title, body = a.title.render(u.language, 128), a.description.render(u.language, 256)
	}
	list := u.choices(root)
	if start >= len(list) {
		start = 0
	}
	end := min(len(list), start+40)
	var labels []string
	for _, choice := range list[start:end] {
		labels = append(labels, choice.title)
	}
	if start > 0 {
		labels = append(labels, "Previous")
	}
	if end < len(list) {
		labels = append(labels, "Next")
	}
	if root != "" {
		labels = append(labels, "Back")
	}
	if len(labels) == 0 {
		body = "No advancements available."
		labels = []string{"OK"}
	}
	closeTab := func() {
		if root != "" {
			u.forward(u.java.AdvancementTab(""))
		}
	}
	u.simple(title, body, labels, func(i int) {
		if i >= end-start {
			switch labels[i] {
			case "Previous":
				u.advancementList(root, start-40)
			case "Next":
				u.advancementList(root, end)
			case "Back":
				u.chooseTab("")
			}
			return
		}
		id := list[start+i].id
		a := u.advancements[id]
		if !a.visible() {
			u.advancementList(root, start)
			return
		}
		if root == "" {
			u.chooseTab(id)
			return
		}
		detail := fmt.Sprintf("%s\n\nProgress: %d/%d", a.description.render(u.language, 256), a.progress, len(a.requirements))
		if parent := u.advancements[a.parent]; a.parent != root && parent.visible() {
			detail += "\nRequires: " + parent.title.render(u.language, 128)
		}
		u.simple(a.title.render(u.language, 128), detail, []string{"Back"}, func(int) { u.advancementList(root, start) }, closeTab)
		u.advancementForm = u.active.id
	}, closeTab)
	u.advancementForm = u.active.id
}

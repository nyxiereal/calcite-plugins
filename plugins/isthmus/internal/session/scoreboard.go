package session

import (
	"cmp"
	"container/heap"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type actorName struct {
	uuid     uuid.UUID
	metadata p.EntityMetadata
	player   bool
}

type scoreFormat struct {
	kind  int32
	value string
}
type scoreObjective struct {
	title  string
	format scoreFormat
}

const (
	maxScores      = 16384
	maxTeams       = 2048
	maxTeamMembers = 16384
)

type scoreRow struct {
	objective, folded string
	index             int
	owner, display    string
	value             int32
	format            scoreFormat
}

// Keep the lowest score at the root so a late high score can replace it.
type scoreHeap []*scoreRow

func rankScore(a, b *scoreRow) int {
	return cmp.Or(cmp.Compare(b.value, a.value), strings.Compare(a.folded, b.folded), strings.Compare(a.owner, b.owner), strings.Compare(a.objective, b.objective))
}
func (h scoreHeap) Len() int           { return len(h) }
func (h scoreHeap) Less(i, j int) bool { return rankScore(h[i], h[j]) > 0 }
func (h scoreHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *scoreHeap) Push(v any) {
	r := v.(*scoreRow)
	r.index = len(*h)
	*h = append(*h, r)
}
func (h *scoreHeap) Pop() any {
	n := len(*h) - 1
	r := (*h)[n]
	(*h)[n] = nil
	*h = (*h)[:n]
	return r
}

type scoreTeam struct {
	prefix, suffix    string
	color, visibility int32
}
type shownScores struct {
	name, title string
	entries     map[string]p.ScoreboardEntry
}
type listedPlayer struct {
	Name string
	ID   int64
}
type playerTag struct{ score string }
type scoreboard struct {
	language   text.Language
	objectives map[string]scoreObjective
	rows       map[string]map[string]*scoreRow
	scores     scoreHeap
	teams      map[string]scoreTeam
	members    map[string]string
	slots      [19]string
	shown      [2]shownScores
	next       int64
	listed     map[string]int64
	players    map[uuid.UUID]string
	actors     map[int32]uuid.UUID
	tags       map[uint64]playerTag
	dirty      bool
}

func newScoreboard(lang text.Language) scoreboard {
	return scoreboard{language: lang, listed: map[string]int64{}, objectives: map[string]scoreObjective{}, rows: map[string]map[string]*scoreRow{}, teams: map[string]scoreTeam{}, members: map[string]string{}, players: map[uuid.UUID]string{}, actors: map[int32]uuid.UUID{}, tags: map[uint64]playerTag{}}
}

func init() {
	register(func(s *session) {
		b := newScoreboard(s.language)
		on(s, b.objective)
		on(s, b.score)
		var teamsChanged bool
		on(s, func(e java.Team) { b.team(e); teamsChanged = true })
		on(s, func(q *actorName) { b.actorName(q, s.bed.Identity.Name) })
		on(s, func(e listedPlayer) {
			if e.ID == 0 {
				delete(b.listed, e.Name)
			} else {
				b.listed[e.Name] = e.ID
			}
			b.dirty = true
		})
		on(s, func(e java.DisplayObjective) {
			if e.Slot >= 0 && int(e.Slot) < len(b.slots) && len(e.Name) <= 128 {
				b.slots[e.Slot] = e.Name
				b.dirty = true
			}
		})
		on(s, func(e java.PlayerInfo) {
			if e.Name != b.players[e.UUID] {
				b.players[e.UUID] = e.Name
				teamsChanged = true
				b.dirty = true
			}
		})
		on(s, func(e java.PlayerRemove) { delete(b.players, e.UUID); b.dirty = true })
		on(s, func(e java.PlayerSpawn) { b.actors[e.EntityID] = e.UUID; b.dirty = true })
		on(s, func(e java.EntityRemove) {
			if _, ok := b.actors[e.EntityID]; ok {
				delete(b.actors, e.EntityID)
				delete(b.tags, s.runtimeID(e.EntityID))
				b.dirty = true
			}
		})
		on(s, func(worldReset) { clear(b.actors); clear(b.tags); b.dirty = true })
		on(s, func(java.Reconfiguring) {
			for i := range b.shown {
				if b.shown[i].name != "" {
					s.send(&packet.RemoveObjective{ObjectiveName: scoreSlots[i]})
				}
			}
			b = newScoreboard(s.language)
		})
		on(s, func(tick) {
			if !b.dirty || s.backlogged() {
				return
			}
			b.dirty = false
			if teamsChanged {
				s.dispatch(teamNames{&b})
				teamsChanged = false
			}
			remaining := 32
			for id, uid := range b.actors {
				name := b.players[uid]
				if name == "" || uid == s.bed.Identity.UUID {
					continue
				}
				runtime := s.runtimeID(id)
				tag := b.tag(name)
				if b.hidden(name, s.bed.Identity.Name) {
					tag = playerTag{}
				}
				old := b.tags[runtime]
				if old != tag {
					if remaining == 0 {
						b.dirty = true
						break
					}
					remaining--
					meta := p.EntityMetadata{p.EntityDataKeyScore: tag.score}
					s.send(&packet.SetActorData{EntityRuntimeID: runtime, EntityMetadata: meta})
					b.tags[runtime] = tag
				}
			}
			for i := range b.shown {
				s.send(b.render(i, s.bed.Identity.Name, b.listed)...)
			}
		})
	})
}

func (b *scoreboard) numberFormat(f *java.NumberFormat) scoreFormat {
	if f == nil {
		return scoreFormat{kind: -1}
	}
	if f.Kind == 1 {
		style, _ := f.Value.(map[string]any)
		m := map[string]any{"text": "0"}
		for _, k := range []string{"color", "bold", "italic", "obfuscated"} {
			m[k] = style[k]
		}
		return scoreFormat{1, strings.TrimSuffix(b.language.Plain(m), "0")}
	}
	return scoreFormat{f.Kind, text.Clip(b.language.Plain(f.Value), 128)}
}

func (b *scoreboard) objective(e java.Objective) {
	if e.Name == "" || len(e.Name) > 128 {
		return
	}
	b.dirty = true
	if e.Action == 1 {
		delete(b.objectives, e.Name)
		for _, row := range b.rows[e.Name] {
			heap.Remove(&b.scores, row.index)
		}
		delete(b.rows, e.Name)
		for i, name := range b.slots {
			if name == e.Name {
				b.slots[i] = ""
			}
		}
		return
	}
	if _, ok := b.objectives[e.Name]; !ok && len(b.objectives) >= 128 {
		return
	}
	b.objectives[e.Name] = scoreObjective{text.Clip(b.language.Plain(e.Title), 256), b.numberFormat(e.Format)}
}
func (b *scoreboard) score(e java.Score) {
	if len(e.Owner) > 128 || len(e.Objective) > 128 {
		return
	}
	b.dirty = true
	if e.Reset {
		for name, rows := range b.rows {
			if row, ok := rows[e.Owner]; ok && (e.Objective == "" || name == e.Objective) {
				delete(rows, e.Owner)
				heap.Remove(&b.scores, row.index)
			}
		}
		return
	}
	if _, ok := b.objectives[e.Objective]; !ok {
		return
	}
	rows := b.rows[e.Objective]
	if rows == nil {
		rows = map[string]*scoreRow{}
		b.rows[e.Objective] = rows
	}
	r := rows[e.Owner]
	if r == nil {
		r = &scoreRow{objective: e.Objective, owner: e.Owner, folded: strings.ToLower(e.Owner), value: e.Value}
		if len(b.scores) >= maxScores {
			worst := b.scores[0]
			if rankScore(r, worst) >= 0 {
				return
			}
			delete(b.rows[worst.objective], worst.owner)
			heap.Pop(&b.scores)
		}
		rows[e.Owner] = r
		heap.Push(&b.scores, r)
	} else if r.value != e.Value {
		r.value = e.Value
		heap.Fix(&b.scores, r.index)
	}
	r.display = text.Clip(b.language.Plain(e.Display), 256)
	r.format = b.numberFormat(e.Format)
}
func (b *scoreboard) team(e java.Team) {
	if e.Name == "" || len(e.Name) > 128 {
		return
	}
	b.dirty = true
	if _, exists := b.teams[e.Name]; exists && (e.Action == 0 || e.Action == 1) {
		for player, team := range b.members {
			if team == e.Name {
				delete(b.members, player)
			}
		}
		if e.Action == 1 {
			delete(b.teams, e.Name)
			return
		}
	}
	if e.Action == 0 || e.Action == 2 {
		if _, ok := b.teams[e.Name]; !ok && len(b.teams) >= maxTeams {
			return
		}
		b.teams[e.Name] = scoreTeam{text.Clip(b.language.Plain(e.Prefix), 128), text.Clip(b.language.Plain(e.Suffix), 128), e.Color, e.NameTags}
	}
	for _, name := range e.Players {
		if len(name) > 128 {
			continue
		}
		if e.Action == 4 {
			if b.members[name] == e.Name {
				delete(b.members, name)
			}
		} else if len(b.members) < maxTeamMembers || b.members[name] != "" {
			b.members[name] = e.Name
		}
	}
}
func (b *scoreboard) name(owner string) string {
	t, ok := b.teams[b.members[owner]]
	if !ok {
		return owner
	}
	return t.display(owner)
}
func (t scoreTeam) display(owner string) string {
	color := ""
	if t.color >= 0 && t.color < 16 {
		color = "§" + string("0123456789abcdef"[t.color])
	}
	return color + t.prefix + "§r" + color + owner + "§r" + color + t.suffix
}

func (b *scoreboard) tag(name string) playerTag {
	var tag playerTag
	slot := b.slots[2]
	obj, ok := b.objectives[slot]
	if !ok {
		return tag
	}
	f := obj.format
	var score int32
	if row := b.rows[slot][name]; row != nil {
		score = row.value
		if row.format.kind >= 0 {
			f = row.format
		}
	}
	n := strconv.Itoa(int(score))
	switch f.kind {
	case 0:
		n = ""
	case 1:
		n = f.value + n
	case 2:
		n = f.value
	}
	tag.score = strings.TrimSpace(n + " §r" + obj.title)
	return tag
}

func (b *scoreboard) sorted(name string, sidebar bool, ids map[string]int64) []*scoreRow {
	if !sidebar {
		rows := make([]*scoreRow, 0, min(len(ids), len(b.rows[name])))
		for owner, id := range ids {
			if r := b.rows[name][owner]; id != 0 && r != nil && !strings.HasPrefix(owner, "#") {
				rows = append(rows, r)
			}
		}
		slices.SortFunc(rows, rankScore)
		return rows
	}
	// A sidebar shows only the best 15 entries, even on a large server.
	rows := make([]*scoreRow, 0, 16)
	for _, r := range b.rows[name] {
		if strings.HasPrefix(r.owner, "#") || len(rows) == 15 && rankScore(r, rows[14]) >= 0 {
			continue
		}
		i, _ := slices.BinarySearchFunc(rows, r, rankScore)
		rows = slices.Insert(rows, i, r)
		rows = rows[:min(15, len(rows))]
	}
	return rows
}

var scoreSlots = [...]string{packet.ScoreboardSlotList, packet.ScoreboardSlotSidebar}

func (b *scoreboard) render(slot int, selfName string, ids map[string]int64) []packet.Packet {
	name := b.slots[slot]
	if slot == 1 {
		if t, ok := b.teams[b.members[selfName]]; ok && t.color >= 0 && t.color < 16 && b.slots[3+t.color] != "" {
			name = b.slots[3+t.color]
		}
	}
	obj, ok := b.objectives[name]
	if !ok {
		name = ""
	}
	key := scoreSlots[slot]
	prev := &b.shown[slot]
	var out []packet.Packet
	if prev.name != name || prev.title != obj.title {
		if prev.name != "" {
			out = append(out, &packet.RemoveObjective{ObjectiveName: key})
		}
		*prev = shownScores{name, obj.title, nil}
		if name != "" {
			out = append(out, &packet.SetDisplayObjective{DisplaySlot: key, ObjectiveName: key, DisplayName: obj.title, CriteriaName: "dummy", SortOrder: packet.ScoreboardSortOrderDescending})
		}
	}
	if name == "" {
		return out
	}
	rows := b.sorted(name, slot == 1, ids)
	next := make(map[string]p.ScoreboardEntry, len(rows))
	var remove, add []p.ScoreboardEntry
	for i, r := range rows {
		old := prev.entries[r.owner]
		entry := p.ScoreboardEntry{EntryID: old.EntryID, ObjectiveName: key, Score: r.value, IdentityType: p.ScoreboardIdentityPlayer, EntityUniqueID: ids[r.owner]}
		if entry.EntryID == 0 {
			b.next++
			entry.EntryID = b.next
		}
		if slot == 1 {
			entry.IdentityType = p.ScoreboardIdentityFakePlayer
			entry.EntityUniqueID = 0
			label := cmp.Or(r.display, b.name(r.owner))
			f := r.format
			if f.kind < 0 {
				f = obj.format
			}
			if f.kind == 2 {
				label += " §r" + f.value
			}
			if i > 0 && rows[i-1].value == r.value || i+1 < len(rows) && rows[i+1].value == r.value {
				// Bedrock breaks ties by label. Use invisible colours to retain Java's order.
				label = "§" + string("0123456789abcde"[i]) + "§r" + label
			}
			entry.DisplayName = text.Clip(label, 512)
		}
		next[r.owner] = entry
		if entry != old {
			add = append(add, entry)
		}
	}
	for owner, old := range prev.entries {
		if next[owner] != old {
			remove = append(remove, p.ScoreboardEntry{EntryID: old.EntryID, ObjectiveName: key})
		}
	}
	if len(remove) > 0 {
		out = append(out, &packet.SetScore{Entries: remove})
	}
	if len(add) > 0 {
		out = append(out, &packet.SetScore{Entries: add})
	}
	prev.entries = next
	return out
}

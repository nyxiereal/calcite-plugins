package session

import (
	"github.com/google/uuid"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

type teamNames struct{ *scoreboard }

// Coalesce team packets and refresh affected actors through the normal metadata budget.
func (a *actors) watchTeams() {
	prior := map[uuid.UUID]bool{}
	on(a.session, func(e teamNames) {
		next := map[uuid.UUID]bool{}
		for name := range e.members {
			if len(name) == 36 {
				if id, err := uuid.Parse(name); err == nil {
					next[id] = true
				}
			}
		}
		for id, name := range e.players {
			if e.members[name] != "" {
				next[id] = true
			}
		}
		for _, v := range a.all {
			if prior[v.uuid] || next[v.uuid] {
				v.metadata = true
				a.dirty[v] = true
			}
		}
		prior = next
	})
}

func (b *scoreboard) hidden(owner, viewer string) bool {
	team, other := b.members[owner], b.members[viewer]
	switch b.teams[team].visibility {
	case 1:
		return true
	case 2:
		return other != "" && other != team
	case 3:
		return other == team
	}
	return false
}

func (b *scoreboard) actorName(q *actorName, viewer string) {
	m := q.metadata
	name, _ := m[p.EntityDataKeyName].(string)
	var owner string
	if q.player {
		owner = b.players[q.uuid]
		if owner == "" {
			owner = name
		}
		name = owner
		m[p.EntityDataKeyAlwaysShowNameTag] = byte(1)
	} else {
		if name == "" || len(b.members) == 0 {
			return
		}
		owner = q.uuid.String()
	}
	if b.hidden(owner, viewer) {
		m[p.EntityDataKeyName] = ""
		if q.player {
			m[p.EntityDataKeyScore] = ""
		}
		m[p.EntityDataKeyAlwaysShowNameTag] = byte(0)
		m.UnsetFlag(p.EntityDataKeyFlags, p.EntityDataFlagShowName)
		m.UnsetFlag(p.EntityDataKeyFlags, p.EntityDataFlagAlwaysShowName)
		return
	}
	if team, ok := b.teams[b.members[owner]]; ok {
		name = team.display(name)
	}
	if name != "" {
		m[p.EntityDataKeyName] = name
	}
}

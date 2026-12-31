package session

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type emote struct {
	player uuid.UUID
	id     uuid.UUID
	xuid   string
	mute   bool
}

func (a *actors) installEmotes() {
	limit := rate.NewLimiter(rate.Every(500*time.Millisecond), 1)
	on(a.session, func(pk *packet.Emote) {
		if !a.ready || a.dead || pk.EntityRuntimeID != self || len(pk.EmoteID) != 36 {
			return
		}
		id, err := uuid.Parse(pk.EmoteID)
		if err != nil || id == uuid.Nil || !limit.Allow() {
			return
		}
		identity := a.bed.Identity
		e := emote{player: identity.UUID, id: id, mute: pk.Flags&packet.EmoteFlagMuteChat != 0}
		if identity.Verified {
			e.xuid = strconv.FormatUint(identity.XUID, 10)
		}
		localSkins.Lock()
		defer localSkins.Unlock()
		for other := range localSkins.online {
			if other != a.session {
				other.post(e)
			}
		}
	})
	on(a.session, func(e emote) {
		runtime := uint64(a.owners[e.player])
		id, ok := a.ids.Java(runtime)
		v := a.all[id]
		if !a.ready || !ok || runtime <= self || v == nil || !v.player || !v.visible || v.uuid != e.player {
			return
		}
		flags := byte(packet.EmoteFlagServerSide)
		if e.mute {
			flags |= packet.EmoteFlagMuteChat
		}
		a.send(&packet.Emote{EntityRuntimeID: runtime, EmoteID: e.id.String(), XUID: e.xuid, Flags: flags})
	})
}

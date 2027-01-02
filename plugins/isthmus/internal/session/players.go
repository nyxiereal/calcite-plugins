package session

import (
	"crypto/md5"
	"strconv"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

// The listener validates skins before handing them to the session. Only
// immutable copies and the bounded post channel cross session boundaries.
var localSkins = struct {
	sync.Mutex
	online map[*session]protocol.Skin
}{online: make(map[*session]protocol.Skin)}

func (s *session) joinSkins() func() {
	localSkins.Lock()
	localSkins.online[s] = s.bed.ClientData.Skin
	localSkins.Unlock()
	return func() {
		localSkins.Lock()
		delete(localSkins.online, s)
		localSkins.Unlock()
	}
}

type wornSkin struct {
	id   uuid.UUID
	skin protocol.Skin
}

type appearance struct {
	id      uuid.UUID
	texture string
	skin    protocol.Skin
}

func localSkin(id uuid.UUID) (protocol.Skin, bool) {
	localSkins.Lock()
	defer localSkins.Unlock()
	for client, look := range localSkins.online {
		if client.bed.Identity.UUID == id {
			return look, true
		}
	}
	return defaultSkin, false
}

type remotePlayer struct {
	moved              bool
	last               java.PlayerMove
	hasSent            bool
	sent               java.PlayerMove
	sentCrawl          bool
	sentSleep          bool
	hasVelocity        bool
	velocity           mgl32.Vec3
	sentVel            mgl32.Vec3
	crawling, sleeping bool
}

type players struct {
	movesPending bool
	pending      map[uuid.UUID]time.Time
	looks        map[uuid.UUID]protocol.Skin
	ids          map[uuid.UUID]int64
	next         int64
	*session
	profiles map[uuid.UUID]java.PlayerInfo
	visible  map[int32]*remotePlayer
}

func init() {
	register(func(s *session) {
		p := &players{session: s, pending: make(map[uuid.UUID]time.Time), profiles: make(map[uuid.UUID]java.PlayerInfo), visible: make(map[int32]*remotePlayer), looks: make(map[uuid.UUID]protocol.Skin), ids: make(map[uuid.UUID]int64)}
		changes := rate.NewLimiter(rate.Every(time.Second*5), 1)
		on(s, func(update *packet.PlayerSkin) {
			if !changes.Allow() {
				return
			}
			if s.skins != nil && !s.config.Unverified {
				s.skins.RememberHead(s.bed.Identity.UUID, update.Skin)
			}
			localSkins.Lock()
			defer localSkins.Unlock()
			localSkins.online[s] = update.Skin
			for client := range localSkins.online {
				client.post(appearance{id: s.bed.Identity.UUID, skin: update.Skin})
			}
		})
		on(s, func(a appearance) {
			info, ok := p.profiles[a.id]
			if !ok || a.texture != "" && a.texture != info.Textures {
				return
			}
			p.changeSkin(wornSkin{a.id, a.skin})
			p.dispatch(headSkin{ID: a.id, Skin: a.skin})
		})
		on(s, p.changeSkin)
		on(s, func(tick) {
			p.flushMoves()
			p.flushSkins(time.Now())
		})
		on(s, p.info)
		on(s, p.spawn)
		on(s, p.move)
		on(s, p.pose)
		on(s, func(e java.Velocity) {
			if v, ok := p.visible[e.EntityID]; ok {
				vel := vector(e.Velocity)
				if vel == v.sentVel || vel.LenSqr() < 1e-6 && v.sentVel.LenSqr() < 1e-6 {
					return
				}
				if p.backlogged() {
					v.velocity = vel
					v.hasVelocity = true
					p.movesPending = true
					return
				}
				v.hasVelocity = false
				v.sentVel = vel
				s.send(&packet.SetActorMotion{EntityRuntimeID: s.runtimeID(e.EntityID), Velocity: vel})
			}
		})
		on(s, func(e java.EntityRemove) { p.hide(e.EntityID) })
		on(s, func(e java.PlayerRemove) { p.remove(e.UUID) })
		on(s, func(worldReset) {
			for id := range p.visible {
				p.hide(id)
			}
		})
		on(s, func(java.Reconfiguring) {
			for id := range p.profiles {
				p.remove(id)
			}
		})
	})
}

func (p *players) hide(id int32) {
	if _, ok := p.visible[id]; ok {
		p.send(&packet.RemoveActor{EntityUniqueID: int64(p.runtimeID(id))})
		delete(p.visible, id)
	}
}

func (p *players) remove(id uuid.UUID) {
	if p.profiles[id].Listed {
		p.unlist(id)
	}
	delete(p.profiles, id)
	delete(p.looks, id)
	delete(p.pending, id)
	delete(p.ids, id)
}

// Bedrock matches local appearance updates against its login UUID. Only Java
// and the server-side profile cache use the Floodgate UUID for this player.
func (p *players) listIdentity(id uuid.UUID) (uuid.UUID, string) {
	if p.ids[id] != self || !p.bed.Identity.Verified {
		return id, ""
	}
	xuid := strconv.FormatUint(p.bed.Identity.XUID, 10)
	// Gophertunnel login.identityFromXUID uses a non-UUID namespace for v3.
	u := md5.Sum([]byte("pocket-auth-1-xuid:" + xuid))
	u[6] = u[6]&15 | 0x30
	u[8] = u[8]&63 | 0x80
	return u, xuid
}

func (p *players) unlist(id uuid.UUID) {
	p.dispatch(listedPlayer{p.profiles[id].Name, 0})
	id, _ = p.listIdentity(id)
	p.send(&packet.PlayerList{Entries: []protocol.PlayerListEntry{{ActionType: protocol.PlayerListActionRemove, UUID: id}}})
}

var defaultSkin = skin.Default()

func (p *players) list(info java.PlayerInfo, id int64) {
	look := p.looks[info.UUID]
	// AddPlayer needs a list entry immediately. Coalesce the login and spawn
	// entries into one deferred appearance update for large remote skins.
	if id != self && (look.PersonaSkin || len(look.SkinData)+len(look.SkinGeometry)+len(look.CapeData) > 64<<10 || len(look.Animations) > 0) {
		p.pending[info.UUID] = time.Now().Add(100 * time.Millisecond)
		look = defaultSkin
	}
	p.listSkin(info, id, look)
}

func (p *players) listSkin(info java.PlayerInfo, id int64, look protocol.Skin) {
	p.dispatch(listedPlayer{info.Name, id})
	wireID, xuid := p.listIdentity(info.UUID)
	name := info.DisplayName
	if name == "" {
		name = info.Name
	}
	p.send(&packet.PlayerList{Entries: []protocol.PlayerListEntry{{ActionType: protocol.PlayerListActionAdd, BuildPlatform: int32(protocol.DeviceUnknown), UUID: wireID, XUID: xuid, EntityUniqueID: id, Username: name, Skin: look}}})
}

func (p *players) info(e java.PlayerInfo) {
	before, known := p.profiles[e.UUID]
	p.profiles[e.UUID] = e
	if !known {
		p.next--
		p.ids[e.UUID] = p.next
		if e.UUID == p.bed.Identity.UUID {
			p.ids[e.UUID] = self
		}
	}
	if !known || e.Textures != before.Textures {
		look, local := localSkin(e.UUID)
		p.looks[e.UUID] = look
		p.dispatch(headSkin{ID: e.UUID, Skin: look})
		if !local && e.Textures != "" && !p.config.Unverified {
			result := p.skins.Request(p.ctx, e.Textures)
			go func() {
				select {
				case p.results <- appearance{id: e.UUID, texture: e.Textures, skin: <-result}:
				case <-p.ctx.Done():
				}
			}()
		}
	}
	if before.Listed && !e.Listed {
		p.unlist(e.UUID)
	}
	if e.Listed && (!before.Listed || before.Name != e.Name || before.DisplayName != e.DisplayName) {
		p.list(e, p.ids[e.UUID])
	}
}

func (p *players) spawn(e java.PlayerSpawn) {
	if e.EntityID == p.joined.EntityID {
		return
	}
	info, ok := p.profiles[e.UUID]
	if !ok {
		return
	}
	p.hide(e.EntityID)
	id := p.runtimeID(e.EntityID)
	p.visible[e.EntityID] = &remotePlayer{last: java.PlayerMove{EntityID: e.EntityID, Position: e.Position, HeadYaw: e.HeadYaw}}
	p.ids[e.UUID] = int64(id)
	p.list(info, int64(id))
	flags := protocol.NewEntityMetadata()
	flags.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagSilent)
	flags.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagClimb)
	flags.SetFlag(protocol.EntityDataKeyFlagsTwo, protocol.EntityDataFlagHiddenWhenInvisible-64)
	flags.SetFlag(protocol.EntityDataKeyFlagsTwo, protocol.EntityDataFlagPushTowardsClosestSpace-64)
	flags.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagShowName)
	flags.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagAlwaysShowName)
	flags[protocol.EntityDataKeyName] = info.Name
	p.dispatch(&actorName{uuid: e.UUID, metadata: flags, player: true})
	flags[protocol.EntityDataKeyWidth] = float32(0.6)
	flags[protocol.EntityDataKeyHeight] = float32(1.8)
	p.send(&packet.AddPlayer{UUID: e.UUID, BuildPlatform: int32(protocol.DeviceUnknown), Username: info.Name, EntityRuntimeID: id, Position: vector(e.Pos), Pitch: e.Rotation.Pitch, Yaw: e.Rotation.Yaw, HeadYaw: e.HeadYaw, GameType: bedrockMode(info.GameMode), EntityMetadata: flags, AbilityData: abilities(int64(id), java.Abilities{}, info.GameMode)})
	if !info.Listed {
		p.unlist(e.UUID)
	}
}

// Bedrock ignores PlayerSkin for listed players. Wait until it has loaded the actor.
func (p *players) changeSkin(a wornSkin) {
	if _, ok := p.profiles[a.id]; !ok {
		return
	}
	p.looks[a.id] = a.skin
	p.pending[a.id] = time.Now().Add(100 * time.Millisecond)
}

func (p *players) flushSkins(now time.Time) {
	if len(p.pending) == 0 || p.backlogged() {
		return
	}
	for id, due := range p.pending {
		if now.Before(due) {
			continue
		}
		delete(p.pending, id)
		info := p.profiles[id]
		p.listSkin(info, p.ids[id], p.looks[id])
		if !info.Listed {
			p.unlist(id)
		}
		// Leave room for terrain and control packets on this tick.
		return
	}
}

func (p *players) pose(e java.EntityFlags) {
	v := p.visible[e.EntityID]
	if v == nil {
		return
	}
	crawling, sleeping := e.Pose == 3 && e.Flags&16 == 0, e.Pose == 2
	if v.crawling != crawling || v.sleeping != sleeping {
		v.crawling, v.sleeping = crawling, sleeping
		p.move(v.last)
	}
}

func (p *players) move(e java.PlayerMove) {
	v := p.visible[e.EntityID]
	if v == nil {
		return
	}
	v.queueMove(e)
	if p.backlogged() {
		p.movesPending = true
		return
	}
	p.sendMove(v)
}

func (v *remotePlayer) queueMove(e java.PlayerMove) {
	e.Teleport = e.Teleport || v.moved && v.last.Teleport
	v.last = e
	v.moved = true
}

func (p *players) flushMoves() {
	if !p.movesPending {
		return
	}
	for id, v := range p.visible {
		if p.backlogged() {
			return
		}
		if v.moved {
			p.sendMove(v)
		}
		if v.hasVelocity {
			v.hasVelocity = false
			if v.velocity != v.sentVel && !(v.velocity.LenSqr() < 1e-6 && v.sentVel.LenSqr() < 1e-6) {
				v.sentVel = v.velocity
				p.send(&packet.SetActorMotion{EntityRuntimeID: p.runtimeID(id), Velocity: v.velocity})
			}
		}
	}
	p.movesPending = false
}

func (p *players) sendMove(v *remotePlayer) {
	e := v.last
	v.last.Teleport = false
	v.moved = false
	if !e.Teleport && v.hasSent && e.Pos == v.sent.Pos && e.Rotation == v.sent.Rotation && e.HeadYaw == v.sent.HeadYaw && e.OnGround == v.sent.OnGround && v.crawling == v.sentCrawl && v.sleeping == v.sentSleep {
		return
	}
	v.hasSent, v.sent, v.sentCrawl, v.sentSleep = true, e, v.crawling, v.sleeping
	pk := movePlayer(p.runtimeID(e.EntityID), e.Position, e.HeadYaw, e.Teleport, e.OnGround)
	if v.crawling {
		pk.Pitch = 0
	}
	if v.sleeping {
		pk.Position[1] = float32(e.Pos.Y) + 0.2
	}
	p.send(pk)
	if e.Teleport {
		// The client ignores head yaw in teleport mode.
		look := *pk
		look.Mode = packet.MoveModeRotation
		look.TeleportData = protocol.Optional[protocol.TeleportData]{}
		p.send(&look)
	}
}

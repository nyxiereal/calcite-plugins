// Package session translates one pair of Java and Bedrock connections.
package session

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

const self = 1

// Touchstone credits up to three seconds of silence. Drain delayed ticks at
// twice the normal rate, with at most four moves in one burst.
const movesPerSecond = 20
const moveBurst = 4

func moveLimits() (peak, moves *rate.Limiter) {
	peak = rate.NewLimiter(2*movesPerSecond, moveBurst)
	moves = rate.NewLimiter(movesPerSecond, 3*movesPerSecond)
	moves.AllowN(time.Now(), moves.Burst()-moveBurst)
	return
}

type tick struct{}
type priorityTick struct{}
type rawInput struct{ packet *packet.PlayerAuthInput }
type staleStops struct{ actions []protocol.PlayerBlockAction }

// staleUse is a click from an input whose movement Java won't get. The client has already shown its result.
type staleUse protocol.UseItemTransactionData
type worldReset struct{ KeepTerrain, RespawnInPlace bool }
type spawned struct{}
type worldStarted struct{}

type authSnap struct {
	valid      bool
	pos        mgl32.Vec3
	pitch, yaw float32
	move       mgl32.Vec2
	inputMode  uint32
	bits       uint16
}

type session struct {
	pendingBed                                *model.Vec3
	sprinting                                 bool // as the client sees it, a round trip ahead of Java
	pendingFlags                              [len(transitions)]int
	teleportPending                           bool
	lateAcks                                  int
	leavingVehicle                            bool
	movedThisInput                            bool
	lastAuth                                  authSnap
	playerState                               playerState
	permissions                               playerPermissions
	local                                     *actor
	clientTick                                uint64
	rockets                                   int
	language                                  text.Language
	grounded                                  bool
	backend                                   backend
	skins                                     *skin.Cache
	riding                                    bool
	results                                   chan any
	ctx                                       context.Context
	bed                                       *bedrock.Player
	backloggedFn                              func() bool
	writePacket                               func(packet.Packet) error
	java                                      *java.Client
	config                                    control.Settings
	locale                                    string
	terrain                                   terrain
	inventory                                 *inventory
	handlers                                  map[reflect.Type][]func(any)
	input                                     chan packet.Packet
	joined                                    java.Joined
	pos                                       java.Position
	started, positioned, ready, spawned, dead bool
	initialised                               bool
	waiting                                   []java.Event
	waitingBytes                              int
	deadline                                  time.Time
	err                                       error
	reason                                    string
}

var features []func(*session)

func register(install func(*session)) { features = append(features, install) }

func on[T any](s *session, fn func(T)) {
	key := reflect.TypeFor[T]()
	s.handlers[key] = append(s.handlers[key], func(v any) { fn(v.(T)) })
}

// post is for optional, immutable worker results only. Drop on overload.
func (s *session) post(result any) bool {
	select {
	case s.results <- result:
		return true
	default:
		return false
	}
}

func (s *session) runtimeID(id int32) uint64 {
	if id == s.joined.EntityID {
		return self
	}
	return uint64(uint32(id)) + 2
}

func (s *session) backlogged() bool {
	if s.backloggedFn != nil {
		return s.backloggedFn()
	}
	return s.bed.Backlogged()
}

// hardBacklogged leaves headroom for teleports, health, inventory answers and chat
// while collapsing even mount movement during a multi-second outage.
func (s *session) hardBacklogged() bool {
	if s.backloggedFn != nil {
		return s.backloggedFn()
	}
	if !s.bed.Backlogged() {
		return false
	}
	packets, bytes := s.bed.SendQueue()
	return packets >= 128 || bytes >= 128<<10
}

func (s *session) dispatch(v any) {
	for _, f := range s.handlers[reflect.TypeOf(v)] {
		if s.err != nil {
			return
		}
		f(v)
	}
}

func (s *session) send(packets ...packet.Packet) {
	for _, pk := range packets {
		if s.err != nil {
			return
		}
		s.playerState.remember(pk)
		s.err = s.writePacket(pk)
	}
}

func (s *session) forward(err error) {
	if s.err == nil && !errors.Is(err, java.ErrNotPlaying) {
		s.err = err
	}
}

// Run owns all feature state. Only the transport readers run concurrently.
func Run(parent context.Context, p *bedrock.Player, c control.Settings, skins *skin.Cache, log func(string)) {
	if !p.Identity.Verified && !c.Unverified {
		_ = p.Disconnect("Xbox verification is required")
		return
	}
	start := time.Now()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer p.Close()
	locale := p.ClientData.LanguageCode
	if locale == "" || len(locale) > 16 {
		locale = "en_us"
	}
	s := &session{
		ctx: ctx, bed: p, writePacket: p.WritePacket, config: c, skins: skins,
		locale: locale, language: text.For(ctx, locale),
		results: make(chan any, 16), handlers: make(map[reflect.Type][]func(any)),
		deadline: time.Now().Add(45 * time.Second),
	}
	if err := s.dial(); err != nil {
		s.connectionFailed(err)
	}
	defer func() {
		if s.java != nil {
			_ = s.java.Close()
		}
	}()
	leave := s.joinSkins()
	defer leave()
	for _, install := range features {
		install(s)
	}
	s.loop()
	if p.Context().Err() != nil {
		if line := dropped(p.Cause(), p.Ended(), s.initialised, time.Since(start)); line != "" {
			log(line)
		}
		return
	}
	if s.err != nil {
		log("Session ended: " + s.err.Error())
	}
	if s.reason == "" {
		s.reason = "Connection to Calcite closed"
	}
	_ = p.Disconnect(s.reason)
}

// dropped describes the end of a session. A client that left before it was in the world has often had a
// packet it can't read.
func dropped(cause error, ended string, initialised bool, after time.Duration) string {
	after = after.Round(100 * time.Millisecond)
	if cause != nil {
		return fmt.Sprintf("Bedrock connection closed after %s: %v", after, cause)
	}
	if !initialised {
		return fmt.Sprintf("Bedrock client left while joining, after %s: %s", after, ended)
	}
	return fmt.Sprintf("Bedrock client left after %s: %s", after, ended)
}

func (s *session) loop() {
	peak, moves := moveLimits()
	clock := time.NewTicker(time.Second / movesPerSecond)
	defer clock.Stop()
	for s.err == nil {
		input := s.input
		if s.ready && peak.Tokens() < 1 && moves.Tokens() >= 1 && !s.teleportPending {
			// Backpressure only while valid moves are being paced at 2x speed.
			// Overflow moves past Touchstone's credit collapse immediately so commands are not delayed.
			input = nil
		}
		select {
		case <-s.ctx.Done():
			s.reason = "Server closed"
			if cause := context.Cause(s.ctx); cause != nil && !errors.Is(cause, context.Canceled) {
				s.reason = cause.Error()
			}
			return
		case <-s.bed.Context().Done():
			return
		case e, ok := <-s.backend.events:
			if !ok {
				if !s.backend.playing {
					s.connectionFailed(s.java.Err())
					continue
				}
				s.err = s.java.Err()
				return
			}
			s.handle(e)
		case result := <-s.results:
			s.dispatch(result)
		case pk := <-input:
			if s.receive(pk, moves) {
				peak.Allow()
			}
		case now := <-clock.C:
			if !s.connectTick(now) {
				return
			}
			if !s.ready && s.backend.until.IsZero() && now.After(s.deadline) {
				s.reason = "Timed out waiting for terrain"
				return
			}
			if s.ready {
				s.dispatch(priorityTick{})
			}
			if s.positioned {
				s.drainTerrain()
			}
			if s.ready {
				s.dispatch(tick{})
			}
		}
	}
}

func authBits(p *packet.PlayerAuthInput) uint16 {
	f := p.InputData.Load
	var bits uint16
	for i, flag := range [...]int{
		packet.InputFlagUp, packet.InputFlagDown, packet.InputFlagLeft, packet.InputFlagRight,
		packet.InputFlagJumpDown, packet.InputFlagAutoJumpingInWater, packet.InputFlagJumping,
		packet.InputFlagStartJumping, packet.InputFlagJumpCurrentRaw, packet.InputFlagAscend,
		packet.InputFlagDescend, packet.InputFlagSneakDown, packet.InputFlagPersistSneak,
		packet.InputFlagDescendBlock, packet.InputFlagSneakCurrentRaw, packet.InputFlagHorizontalCollision,
	} {
		if f(flag) {
			bits |= 1 << i
		}
	}
	return bits
}

func snapshotAuth(p *packet.PlayerAuthInput) authSnap {
	return authSnap{
		valid:     true,
		pos:       p.Position,
		pitch:     p.Pitch,
		yaw:       p.Yaw,
		move:      p.MoveVector,
		inputMode: p.InputMode,
		bits:      authBits(p),
	}
}

func (s *session) collapsibleInput(p *packet.PlayerAuthInput) bool {
	if !s.ready || s.teleportPending || s.riding || !s.lastAuth.valid || len(s.input) == 0 {
		return false
	}
	if _, ok := p.BlockActions.Value(); ok {
		return false
	}
	if _, ok := p.ItemInteractionData.Value(); ok {
		return false
	}
	if _, ok := p.ItemStackRequest.Value(); ok {
		return false
	}
	f := p.InputData.Load
	if f(packet.InputFlagStartUsingItem) || f(packet.InputFlagMissedSwing) || f(packet.InputFlagJumpPressedRaw) || f(packet.InputFlagHandledTeleport) {
		return false
	}
	for _, pair := range transitions {
		if f(pair[0]) || f(pair[1]) {
			return false
		}
	}
	if s.pendingFlags != [len(transitions)]int{} {
		return false
	}
	a := s.lastAuth
	return p.Position == a.pos && p.Pitch == a.pitch && p.Yaw == a.yaw && p.MoveVector == a.move && p.InputMode == a.inputMode && authBits(p) == a.bits
}

func (s *session) staleInput(pk *packet.PlayerAuthInput) {
	if r, ok := pk.ItemStackRequest.Value(); ok && s.inventory != nil {
		if s.ready {
			s.inventory.requests([]protocol.ItemStackRequest{r})
		} else if s.started {
			s.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: r.RequestID, Status: protocol.ItemStackResponseStatusError}}})
		}
	}
	if s.ready {
		if actions, ok := pk.BlockActions.Value(); ok && len(actions) > 0 && len(actions) <= 16 {
			s.dispatch(staleStops{actions})
		}
		if use, ok := pk.ItemInteractionData.Value(); ok {
			s.dispatch(staleUse(use))
		}
	}
}

// lateAck lets a few teleport answers past the movement limit, so that a burst cannot leave the player waiting.
func (s *session) lateAck(pk *packet.PlayerAuthInput) bool {
	if !s.teleportPending || s.lateAcks >= 3 || !pk.InputData.Load(packet.InputFlagHandledTeleport) {
		return false
	}
	s.lateAcks++
	return true
}

func (s *session) receive(pk packet.Packet, moves *rate.Limiter) bool {
	switch pk := pk.(type) {
	case *packet.PlayerAuthInput:
		if !s.ready {
			s.mergeFlags(pk, false)
			s.staleInput(pk)
			return false
		}
		if s.collapsibleInput(pk) {
			if pk.Tick > s.clientTick {
				s.clientTick = pk.Tick
			}
			return false
		}
		if !moves.Allow() && !s.lateAck(pk) {
			s.mergeFlags(pk, false)
			s.staleInput(pk)
			return false
		}
		s.mergeFlags(pk, true)
		s.clientTick = pk.Tick
		s.movedThisInput = false
		s.dispatch(rawInput{pk})
		return s.movedThisInput
	case *packet.PlayerAction:
		if s.ready {
			s.dispatch(pk)
		} else if pk.ActionType == protocol.PlayerActionDimensionChangeDone {
			s.restorePlayer(pk)
		}
	case *packet.SetLocalPlayerAsInitialised:
		s.initialised = true
		s.dispatch(pk)
	case *packet.Respawn, *packet.ServerBoundLoadingScreen, *packet.ModalFormResponse:
		s.dispatch(pk)
	default:
		if s.ready {
			s.dispatch(pk)
		}
	}
	return false
}

func (s *session) readBedrock() {
	for {
		pk, err := s.bed.ReadPacket()
		if err != nil {
			return
		}
		select {
		case s.input <- pk:
		case <-s.ctx.Done():
			return
		case <-s.bed.Context().Done():
			return
		}
	}
}

func (s *session) reset(keep bool) {
	s.pendingBed = nil
	s.clientTick = 0
	s.pendingFlags = [len(transitions)]int{}
	s.teleportPending = false
	s.leavingVehicle = false
	s.lastAuth = authSnap{}
	s.ready, s.positioned, s.grounded = false, false, false
	s.waiting = nil
	s.waitingBytes = 0
	s.deadline = time.Now().Add(90 * time.Second)
	s.dispatch(worldReset{KeepTerrain: keep, RespawnInPlace: keep && s.dead && s.spawned})
}

// One Java player-list packet can decode into thousands of updates. Keep
// consecutive updates together until Bedrock can receive their skin packets.
type pendingPlayers []java.Event

func (s *session) handle(e java.Event) {
	switch v := e.(type) {
	case java.Objective, java.DisplayObjective, java.Score, java.Team,
		java.RecipeUpdate, java.Tags, java.Advancements, java.AdvancementTab:
		// These handlers cache the state. Only their visible effects need a position.
		s.dispatch(v)
		return
	case java.Dialog, java.CodeOfConduct:
		s.dispatch(v)
		return
	case java.Disconnect:
		if (v.Phase == "login" || v.Phase == "configuration") && restarting(v.Reason) {
			s.retry(v.Reason)
			return
		}
		s.reason = v.Reason
		s.err = errors.New("Java disconnect")
		return
	case java.Transfer:
		if sameServer(s.config.JavaAddress, v) {
			s.backend.cookies = v.Cookies
			if s.backend.cookies == nil {
				s.backend.cookies = make(map[string][]byte)
			}
			s.retry("")
			return
		}
		s.reason = "This Bedrock bridge cannot transfer you to a different server"
		s.err = errors.New("unsupported Java login requirement")
		return
	case java.Reconfiguring:
		s.backend.playing = false
		s.reset(false)
	case java.Joined:
		s.backend = backend{events: s.backend.events, playing: true}
		s.reason = ""
		s.deadline = time.Now().Add(90 * time.Second)
		if !s.started {
			s.terrain.overworld = v.Registries.Overworld
		}
		s.joined = v
		s.joined.Dimension.Overworld = s.terrain.overworld
		s.joined.Dimension.NetherRoof = s.config.NetherRoofWorkaround
	case java.Respawn:
		v.Dimension.Overworld = s.terrain.overworld
		v.Dimension.NetherRoof = s.config.NetherRoofWorkaround
		old := s.local
		s.reset(v.Dimension == s.joined.Dimension)
		s.joined.Dimension = v.Dimension
		s.joined.GameMode = v.GameMode
		s.dispatch(v)
		if v.KeepData&1 == 0 {
			s.playerState.attributes = nil
		} else {
			if old != nil && s.local != nil {
				s.local.health = old.health
			}
			s.dispatch(java.Attributes{EntityID: s.joined.EntityID, Attributes: s.playerState.attributes})
		}
		return
	case java.Position:
		s.pos = v
		if !s.positioned {
			s.positioned = true
			s.enterWorld()
			if s.err != nil {
				return
			}
			for _, event := range s.waiting {
				if players, ok := event.(pendingPlayers); ok {
					for _, update := range players {
						s.dispatch(update)
					}
					continue
				}
				s.dispatch(event)
			}
			s.waiting = nil
			s.waitingBytes = 0
		}
	default:
		if !s.positioned {
			if len(s.handlers[reflect.TypeOf(e)]) == 0 {
				return
			}
			s.waitingBytes += eventBytes(reflect.ValueOf(e))
			if len(s.waiting) >= 4096 || s.waitingBytes > 16<<20 {
				s.err = errors.New("too many events before position")
				return
			}
			switch e.(type) {
			case java.PlayerInfo, java.PlayerRemove:
				if last := len(s.waiting) - 1; last >= 0 {
					if group, ok := s.waiting[last].(pendingPlayers); ok && len(group) < 256 {
						s.waiting[last] = append(group, e)
						return
					}
				}
				e = pendingPlayers{e}
			}
			s.waiting = append(s.waiting, e)
			return
		}
	}
	s.dispatch(e)
}

// Only early, decoded Java events need an allocation budget. They contain
// plain, acyclic data. Count backing arrays too, without serialising chunks.
func eventBytes(v reflect.Value) int {
	if !v.IsValid() {
		return 0
	}
	size := int(v.Type().Size())
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		size += eventBytes(v.Elem())
	case reflect.String:
		size += v.Len()
	case reflect.Slice, reflect.Array:
		n := v.Len()
		if v.Kind() == reflect.Slice {
			n = v.Cap()
		}
		size += n * int(v.Type().Elem().Size())
		switch v.Type().Elem().Kind() {
		case reflect.Pointer, reflect.Struct, reflect.Interface, reflect.String, reflect.Slice, reflect.Map:
			for i := 0; i < v.Len(); i++ {
				size += eventBytes(v.Index(i))
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			size += eventBytes(v.Field(i))
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			size += eventBytes(it.Key()) + eventBytes(it.Value())
		}
	}
	return size
}

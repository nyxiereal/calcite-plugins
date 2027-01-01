package entity

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects/wire"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"math"
	"strconv"
	"strings"
)

// Context supplies session registries and resolvers. Registries use namespaced Java keys.
type Context struct {
	Registries    map[string][]string
	Items         items.Context
	Block         func(uint32) uint32
	DefaultState  func(string) (uint32, bool)
	Unique        func(int32) int64
	Owner         func(uuid.UUID) int64
	PropertyIndex func(bedrock, property string) (uint32, bool)
	GameTime      int64
}

func (c Context) registry(key string, id int32) string {
	entries := c.Registries["minecraft:"+key]
	if id < 0 || int(id) >= len(entries) || len(entries[id]) > 256 {
		return ""
	}
	return strings.TrimPrefix(entries[id], "minecraft:")
}
func (c Context) unique(id int32) int64 {
	if id == 0 || c.Unique == nil {
		return 0
	}
	return c.Unique(id)
}

// State belongs to one Java entity. Apply merges partial updates only after validation.
type State struct {
	Speed, FlyingSpeed                        float32
	LocalRider, BoatSeat, GhastSeat, wasRider bool
	row                                       [2]float32
	LocalPlayer                               bool
	Render                                    func(any) string
	Type                                      Type
	SpawnData                                 int32
	data                                      map[string]any
	Saddled                                   bool
	Seat                                      *mgl32.Vec3
	Scale                                     float32
}

func (t Type) NewState(spawnData int32) *State {
	return &State{Type: t, SpawnData: spawnData, Scale: 1, data: map[string]any{"AIR_SUPPLY": int32(300), "HAS_LEFT_HORN": true, "HAS_RIGHT_HORN": true, "DIRECTION": int32(3), "COLOR": int32(16), "SHOW_BOTTOM": true, "RADIUS": float32(3), "SIZE": int32(1), "PUMPKIN": int32(16), "FUSE": int32(80)}}
}
func (s *State) Apply(raw []byte) error {
	values, err := s.Type.DecodeMetadata(raw)
	if err != nil {
		return err
	}
	if s.data == nil {
		return wire.ErrInvalid
	}
	for _, v := range values {
		if v.Data != nil && (v.Serializer == COMPONENT || v.Serializer == OPTIONAL_COMPONENT) {
			v.Data = items.Context{Render: s.Render}.Text(v.Data)
		}
		s.data[v.Name] = v.Data
	}
	return nil
}
func (s *State) integer(key string) int32  { v, _ := s.data[key].(int32); return v }
func (s *State) boolean(key string) bool   { v, _ := s.data[key].(bool); return v }
func (s *State) number(key string) float32 { v, _ := s.data[key].(float32); return v }
func (s *State) text(key string) string    { v, _ := s.data[key].(string); return v }

// Snapshot includes special spawn data that cannot travel in SetActorData.
type Snapshot struct {
	Identifier               string
	Metadata                 p.EntityMetadata
	Properties               p.EntityProperties
	Translation              mgl32.Vec3
	Item                     items.Stack
	Profile                  Profile
	Painting                 string
	Direction, Rotation      int32
	Health, Absorption       float32
	HasHealth, HasAbsorption bool
	LeftHanded               bool
	SkinParts                byte
	ShoulderParrots          [2]int32
	SoundVariant             string
}

func flag(m p.EntityMetadata, index uint8, on bool) {
	key := uint32(p.EntityDataKeyFlags)
	if index >= 64 {
		index -= 64
		key = p.EntityDataKeyFlagsTwo
	}
	if on {
		m.SetFlag(key, index)
	} else {
		m.UnsetFlag(key, index)
	}
}
func bit(on bool) byte {
	if on {
		return 1
	}
	return 0
}

func (s *State) Snapshot(c Context) Snapshot {
	m := p.NewEntityMetadata()
	t := s.Type
	name := t.name()
	v := Snapshot{Identifier: t.Bedrock, Metadata: m, ShoulderParrots: [2]int32{-1, -1}}
	shared, pose := s.integer("SHARED_FLAGS"), s.integer("POSE")
	scale := s.Scale
	if !(scale > 0 && scale <= 64) {
		scale = 1
	}
	width, height := t.Width, t.Height
	baby := s.boolean("BABY")
	f := func(i uint8, on bool) {
		if on {
			flag(m, i, true)
		}
	}
	f(p.EntityDataFlagHiddenWhenInvisible, true)
	switch name {
	case "cod", "salmon", "tropical_fish", "pufferfish", "tadpole":
	default:
		f(p.EntityDataFlagClimb, true)
	}
	f(p.EntityDataFlagPushTowardsClosestSpace, name == "player")
	f(p.EntityDataFlagOnFire, shared&1 != 0)
	f(p.EntityDataFlagSneaking, shared&2 != 0 || pose == 5)
	f(p.EntityDataFlagSprinting, shared&8 != 0)
	f(p.EntityDataFlagSwimming, shared&16 != 0)
	f(p.EntityDataFlagCrawling, pose == 3 && shared&16 == 0)
	f(p.EntityDataFlagInvisible, shared&32 != 0)
	f(p.EntityDataFlagGliding, shared&128 != 0 || pose == 1)
	// Java supplies actor sounds. Keep client-side footsteps for the local player.
	f(p.EntityDataFlagSilent, !s.LocalPlayer)
	f(p.EntityDataFlagHasGravity, !s.boolean("NO_GRAVITY"))
	f(p.EntityDataFlagHasCollision, width > 0 && height > 0)
	f(p.EntityDataFlagSleeping, pose == 2)
	f(p.EntityDataFlagCroaking, pose == 8)
	f(p.EntityDataFlagDigestMob, pose == 9)
	f(p.EntityDataFlagSitting, pose == 10)
	f(p.EntityDataFlagRoaring, pose == 11)
	f(p.EntityDataFlagSniffing, pose == 12)
	f(p.EntityDataFlagEmerging, pose == 13)
	f(p.EntityDataFlagDigging, pose == 14)
	f(p.EntityDataFlagCharging, pose == 17 || s.boolean("IS_CHARGING") || s.boolean("IS_CHARGING_CROSSBOW"))
	f(p.EntityDataFlagJumpGoal, pose == 6)
	f(p.EntityDataFlagDamageNearbyMobs, pose == 4 || s.integer("LIVING_ENTITY_FLAGS")&4 != 0)
	f(p.EntityDataFlagUsingItem, s.integer("LIVING_ENTITY_FLAGS")&1 != 0 || s.boolean("USING_ITEM"))
	f(p.EntityDataFlagNoAI, s.integer("MOB_FLAGS")&1 != 0 || s.boolean("IMMOVABLE"))
	f(p.EntityDataFlagAngry, s.integer("MOB_FLAGS")&4 != 0 || s.integer("CLIENT_ANGER_LEVEL") >= 80)
	f(p.EntityDataFlagSaddled, s.Saddled)
	s.mountMetadata(m)
	f(p.EntityDataFlagBaby, baby)
	if baby {
		scale *= .5
	}
	f(p.EntityDataFlagChested, s.boolean("CHEST"))
	f(p.EntityDataFlagDancing, s.boolean("DANCING") || s.boolean("IS_DANCING"))
	f(p.EntityDataFlagDash, s.boolean("DASH"))
	f(p.EntityDataFlagSheared, s.boolean("SHEARED"))
	f(p.EntityDataFlagPlayingDead, s.boolean("PLAYING_DEAD"))
	f(p.EntityDataFlagStanding, s.boolean("STANDING"))
	f(p.EntityDataFlagLayingDown, s.boolean("IS_LYING"))
	f(p.EntityDataFlagPregnant, s.boolean("HAS_EGG"))
	f(p.EntityDataFlagLayingEgg, s.boolean("LAYING_EGG"))
	f(p.EntityDataFlagInterested, s.boolean("INTERESTED"))
	f(p.EntityDataFlagTrusting, s.boolean("TRUSTING"))
	f(p.EntityDataFlagCelebrating, s.boolean("IS_CELEBRATING"))
	f(p.EntityDataFlagCasting, s.integer("SPELL_CASTING") != 0)
	f(p.EntityDataFlagMoving, s.boolean("MOVING"))
	f(p.EntityDataFlagConverting, s.boolean("CONVERTING") || s.boolean("DROWNED_CONVERSION") || s.boolean("STRAY_CONVERSION") || s.boolean("FROSTBITE_CONVERSION"))
	if until, ok := s.data["ANGER_END_TIME"].(int64); ok {
		f(p.EntityDataFlagAngry, until > c.GameTime)
	}
	if s.Seat != nil {
		m[p.EntityDataKeySeatOffset] = *s.Seat
		f(p.EntityDataFlagRiding, true)
	} else {
		m[p.EntityDataKeySeatOffset] = mgl32.Vec3{}
	}
	air := min(max(s.integer("AIR_SUPPLY"), 0), 32767)
	m[p.EntityDataKeyAirSupply] = int16(air)
	m[p.EntityDataKeyAirSupplyMax] = int16(300)
	f(p.EntityDataFlagBreathing, air >= 300)
	m[p.EntityDataKeyFreezingEffectStrength] = float32(min(140, max(0, s.integer("TICKS_FROZEN")))) / 140
	title, always := s.text("CUSTOM_NAME"), s.boolean("CUSTOM_NAME_VISIBLE")
	if bed, ok := s.BedPosition(); ok {
		if name == "player" {
			m[p.EntityDataKeyPlayerFlags] = byte(2)
			f(p.EntityDataFlagSleeping, true)
		}
		m[p.EntityDataKeyBedPosition] = bed
	}
	if effectsList, ok := s.data["EFFECT_PARTICLES"].([]effects.Particle); ok {
		var red, green, blue, count uint32
		for _, particle := range effectsList {
			if particle.Name() == "entity_effect" {
				red += particle.Color >> 16 & 255
				green += particle.Color >> 8 & 255
				blue += particle.Color & 255
				count++
			}
		}
		if count == 0 {
			count = 1
		}
		m[p.EntityDataKeyEffectColor] = int32(red/count<<16 | green/count<<8 | blue/count)
	}
	m[p.EntityDataKeyEffectAmbience] = bit(s.boolean("EFFECT_AMBIENCE"))
	v.Health, v.HasHealth = s.data["HEALTH"].(float32)
	v.Absorption, v.HasAbsorption = s.data["PLAYER_ABSORPTION"].(float32)
	if t.BoatVariant >= 0 || strings.HasSuffix(name, "minecart") {
		m[p.EntityDataKeyHurt] = s.integer("HURT")
		m[p.EntityDataKeyHurtDirection] = s.integer("HURTDIR")
		m[p.EntityDataKeyStructuralIntegrity] = int32(min(100, max(0, 40-s.number("DAMAGE"))))
	}
	if t.BoatVariant >= 0 {
		m[p.EntityDataKeyVariant] = t.BoatVariant
		m[p.EntityDataKeyIsBuoyant] = byte(1)
		m[p.EntityDataKeyBubbleTime] = s.integer("BUBBLE_TIME")
		if !s.LocalRider {
			width, height = .6, 1.6
		}
	}
	if strings.HasSuffix(name, "minecart") {
		state := s.integer("CUSTOM_DISPLAY_BLOCK")
		offset, ok := s.data["DISPLAY_OFFSET"].(int32)
		if !ok {
			offset = 6
		}
		if state == 0 && c.DefaultState != nil && (name == "furnace_minecart" || name == "spawner_minecart" || name == "command_block_minecart") {
			if id, ok := c.DefaultState("minecraft:" + strings.TrimSuffix(name, "_minecart")); ok {
				state = int32(id)
			}
		}
		m[p.EntityDataKeyCustomDisplay] = bit(state != 0 && c.Block != nil)
		m[p.EntityDataKeyDisplayOffset] = offset
		if state != 0 && c.Block != nil {
			m[p.EntityDataKeyDisplayBlockState] = int32(c.Block(uint32(state)))
		}
		if name == "command_block_minecart" {
			m[p.EntityDataKeyContainerType] = byte(16)
			m[p.EntityDataKeyContainerSize] = int32(1)
			m[p.EntityDataKeyHasCommandBlock] = byte(1)
			m[p.EntityDataKeyCommandName] = s.text("COMMAND_NAME")
			m[p.EntityDataKeyLastCommandOutput] = s.text("LAST_OUTPUT")
		}
	}
	for _, key := range [...]string{"ITEM", "ITEM_STACK", "FIREWORKS_ITEM"} {
		if stack, ok := s.data[key].(items.Stack); ok {
			v.Item = stack
			break
		}
	}
	if strings.HasSuffix(name, "_display") {
		a, _ := s.data["TRANSLATION"].([3]float32)
		v.Translation = mgl32.Vec3(a)
		if dims, ok := s.data["SCALE"].([3]float32); ok {
			scale *= min(64, max(0, dims[1]))
		}
		flag(m, p.EntityDataFlagHasGravity, false)
		flag(m, p.EntityDataFlagHasCollision, false)
	}
	switch name {
	case "mannequin", "player":
		switch pose {
		case 5:
			height = 1.5
		case 1, 3, 4:
			height = .6
		case 2, 7:
			width = .2
			height = .2
		}
		v.Profile, _ = s.data["PROFILE"].(Profile)
		if name == "mannequin" {
			desc := s.text("DESCRIPTION")
			m[p.EntityDataKeyScore] = desc
			if desc != "" {
				if title == "" {
					title = v.Profile.Name
				}
				if title == "" {
					title = items.Context{Render: s.Render}.Text(map[string]any{"translate": "entity.minecraft.mannequin", "fallback": "Mannequin"})
				}
				always = true
			}
		}
		if _, ok := s.data["PLAYER_MAIN_HAND"]; ok {
			v.LeftHanded = s.integer("PLAYER_MAIN_HAND") == 0
		}
		v.SkinParts = byte(s.integer("PLAYER_MODE_CUSTOMISATION"))
		if score, ok := s.data["SCORE"].(int32); ok {
			m[p.EntityDataKeyScore] = strconv.Itoa(int(score))
		}
		for i, k := range [...]string{"SHOULDER_PARROT_LEFT", "SHOULDER_PARROT_RIGHT"} {
			if a, ok := s.data[k].(int32); ok {
				v.ShoulderParrots[i] = a
			}
		}
	case "armor_stand":
		b := s.integer("CLIENT_FLAGS")
		if b&1 != 0 {
			scale *= .5
			f(p.EntityDataFlagBaby, true)
		}
		if b&16 != 0 {
			width = 0
			height = 0
			flag(m, p.EntityDataFlagHasCollision, false)
		}
		f(p.EntityDataFlagAngry, b&4 == 0)
		f(p.EntityDataFlagAdmiring, b&8 != 0)
		s.armorPose(m)
	case "text_display":
		title = s.text("TEXT")
		always = true
		scale = 0
	case "marker", "interaction":
		f(p.EntityDataFlagInvisible, true)
		scale = 0
		if name == "interaction" {
			// Scale 0 also takes the hit box away, so nobody could click it.
			scale = 1
			width = min(64, max(0, s.number("WIDTH")))
			height = min(64, max(0, s.number("HEIGHT")))
			flag(m, p.EntityDataFlagHasCollision, width > 0 && height > 0)
		}
	case "item_frame", "glow_item_frame", "painting":
		v.Direction = s.integer("DIRECTION")
		v.Rotation = s.integer("ROTATION") & 7
		v.Painting = c.registry("painting_variant", s.integer("PAINTING_VARIANT"))
	case "falling_block", "block_display":
		id := s.SpawnData
		if name == "block_display" {
			id = s.integer("BLOCK_STATE")
		}
		if c.Block != nil && id >= 0 && id <= 1<<24 {
			m[p.EntityDataKeyVariant] = int32(c.Block(uint32(id)))
		}
	case "experience_orb":
		m[p.EntityDataKeyValue] = s.integer("VALUE")
	case "arrow", "spectral_arrow", "trident":
		f(p.EntityDataFlagCritical, s.integer("FLAGS")&1 != 0)
		f(p.EntityDataFlagBribed, name == "spectral_arrow")
		f(p.EntityDataFlagEnchanted, s.boolean("FOIL"))
		if color, ok := s.data["EFFECT_COLOR"].(int32); ok {
			m[p.EntityDataKeyEffectColor] = color
		}
		m[p.EntityDataKeyOwner] = c.unique(s.SpawnData)
	case "fishing_bobber":
		m[p.EntityDataKeyOwner] = c.unique(s.SpawnData)
		m[p.EntityDataKeyTarget] = int64(0)
		if id := s.integer("HOOKED_ENTITY"); id > 0 {
			m[p.EntityDataKeyTarget] = c.unique(id - 1)
		}
		f(p.EntityDataFlagMoving, s.boolean("BITING"))
	case "firework_rocket":
		if item, err := c.Items.Bedrock(v.Item, 1); err == nil && item.Stack.NBTData != nil {
			m[p.EntityDataKeyDisplayFirework] = item.Stack.NBTData
		}
		if id, ok := s.AttachedTarget(); ok {
			m[p.EntityDataKeyOwner] = c.unique(id)
		}
	case "lingering_potion":
		f(p.EntityDataFlagLingering, true)
	case "end_crystal":
		f(p.EntityDataFlagShowBottom, s.boolean("SHOW_BOTTOM"))
		target, _ := s.data["BEAM_TARGET"].(p.BlockPos)
		m[p.EntityDataKeyBlockTarget] = target
	case "tnt":
		f(p.EntityDataFlagIgnited, true)
		m[p.EntityDataKeyFuseTime] = s.integer("FUSE")
	case "area_effect_cloud":
		radius := max(0, min(s.number("RADIUS"), 64))
		width = radius * 2
		m[p.EntityDataKeyDataRadius] = radius
		m[p.EntityDataKeyDataWaiting] = bit(s.boolean("WAITING"))
		m[p.EntityDataKeyDataDuration] = int32(math.MaxInt32)
		if fx, ok := s.data["PARTICLE"].(effects.Particle); ok {
			m[p.EntityDataKeyEffectColor] = int32(fx.Color)
			m[p.EntityDataKeyDataParticle] = int32(packet.ParticleTypeMobSpell)
		}
	case "creeper":
		dir := s.integer("SWELL_DIR")
		m[p.EntityDataKeySwellDirection] = dir
		f(p.EntityDataFlagIgnited, dir > 0 || s.boolean("IS_IGNITED"))
		f(p.EntityDataFlagPowered, s.boolean("IS_POWERED"))
	case "slime", "magma_cube", "sulfur_cube":
		scale *= .1 + float32(min(127, max(1, s.integer("SIZE"))))
	case "phantom":
		scale *= 1 + float32(min(64, max(0, s.integer("SIZE"))))*.15
	case "giant":
		scale *= 6
	case "shulker":
		f(p.EntityDataFlagCollidable, true)
		f(p.EntityDataFlagBribed, true)
		f(p.EntityDataFlagRenderWhenInvisible, true)
		m[p.EntityDataKeyAttachFace] = s.integer("ATTACH_FACE")
		m[p.EntityDataKeyPeekID] = byte(s.integer("PEEK"))
		color := s.integer("COLOR")
		if color <= 15 {
			color = 15 - color
		} else {
			color = 16
		}
		m[p.EntityDataKeyVariant] = color
	case "wither":
		for i, k := range [...]string{"TARGET_A", "TARGET_B", "TARGET_C"} {
			m[p.EntityDataKeyTargetA+uint32(i)] = c.unique(s.integer(k))
		}
		m[p.EntityDataKeyInvulnerableTicks] = s.integer("INV")
		m[p.EntityDataKeyAerialAttack] = int16(bit(s.integer("INV") < 165))
	case "wither_skull":
		if s.boolean("DANGEROUS") {
			v.Identifier = "minecraft:wither_skull_dangerous"
		}
	case "ender_dragon":
		phase := s.integer("PHASE")
		f(p.EntityDataFlagSitting, phase >= 5 && phase <= 7)
		f(p.EntityDataFlagFireImmune, true)
	case "guardian", "elder_guardian":
		m[p.EntityDataKeyTarget] = c.unique(s.integer("ATTACK_TARGET"))
		f(p.EntityDataFlagElder, name == "elder_guardian")
	case "enderman":
		f(p.EntityDataFlagAngry, s.boolean("CREEPY"))
		if c.Block != nil {
			m[p.EntityDataKeyCarryBlockRuntimeID] = int32(c.Block(uint32(s.integer("CARRY_STATE"))))
		}
	}
	s.variants(c, &v)
	m[p.EntityDataKeyWidth] = width
	m[p.EntityDataKeyHeight] = height
	m[p.EntityDataKeyScale] = min(128, max(0, scale))
	if name != "player" || title != "" {
		m[p.EntityDataKeyName] = title
		f(p.EntityDataFlagShowName, title != "")
		f(p.EntityDataFlagAlwaysShowName, always)
		m[p.EntityDataKeyAlwaysShowNameTag] = bit(always)
	} else {
		f(p.EntityDataFlagShowName, true)
		f(p.EntityDataFlagAlwaysShowName, true)
	}
	return v
}

func (s *State) Baby() bool    { return s.boolean("BABY") }
func (s *State) Sitting() bool { return s.integer("POSE") == 10 }

func (s *State) BedPosition() (p.BlockPos, bool) {
	bed, ok := s.data["SLEEPING_POS"].(p.BlockPos)
	return bed, ok
}
func (s *State) AttachedTarget() (int32, bool) {
	id, ok := s.data["ATTACHED_TO_TARGET"].(int32)
	return id, ok
}

func (s *State) Silent() bool { return s.boolean("SILENT") }
func (s *State) NoAI() bool   { return s.integer("MOB_FLAGS")&1 != 0 }

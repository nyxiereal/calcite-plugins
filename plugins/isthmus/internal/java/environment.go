package java

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type GameEvent struct {
	ID    byte
	Param float32
}
type Credits struct{}
type Difficulty struct {
	Level  byte
	Locked bool
}
type GameRules struct{ Values map[string]string }
type TickingState struct {
	Rate   float32
	Frozen bool
}
type TickingStep struct{ Steps int32 }
type SimulationDistance struct{ Distance int32 }
type SpawnPosition struct {
	Dimension string
	Pos       model.BlockPos
	Rotation  model.Rotation
}
type Camera struct{ EntityID int32 }
type LookAt struct {
	From             int32
	Pos              model.Vec3
	EntityID, Anchor int32
}
type Border struct {
	Action                                string
	X, Z, OldSize, Size                   float64
	Millis                                int64
	MaxSize, WarningTime, WarningDistance int32
}
type Waypoint struct {
	Action, Kind int32
	UUID         uuid.UUID
	Name, Style  string
	Color        *uint32
	Pos          model.BlockPos
	Angle        float32
}

func init() {
	play.register((*session).environment, 11, 41, 73, 96, 100, 114, 131, 132)
	play.register((*session).border, 45, 91, 92, 93, 94, 95)
	play.register((*session).waypoint, 142)
}

func (s *session) environment(r *reader) error {
	var e Event
	switch r.id {
	case 11:
		e = Difficulty{byte(r.varint() & 3), r.bool()}
	case 41:
		rules := make(map[string]string)
		for range r.count(4096) {
			key := r.str(32767)
			rules[key] = r.str(32767)
			if r.err != nil {
				return r.err
			}
		}
		e = GameRules{rules}
	case 73:
		look := LookAt{From: r.varint(), Pos: r.vec(), EntityID: -1}
		if r.bool() {
			look.EntityID, look.Anchor = r.varint(), r.varint()
		}
		e = look
	case 96:
		e = Camera{r.varint()}
	case 100:
		e = SpawnPosition{r.str(32767), r.blockPos(), r.rot()}
	case 114:
		e = SimulationDistance{r.varint()}
	case 131:
		e = TickingState{r.f32(), r.bool()}
	case 132:
		e = TickingStep{r.varint()}
	}
	return s.publish(r, e)
}

func (s *session) border(r *reader) error {
	var e Border
	switch r.id {
	case 45:
		e.Action = "initialize"
		e.X, e.Z, e.OldSize, e.Size = r.f64(), r.f64(), r.f64(), r.f64()
		e.Millis = int64(r.variable(64))
		e.MaxSize, e.WarningDistance, e.WarningTime = r.varint(), r.varint(), r.varint()
	case 91:
		e.Action, e.X, e.Z = "center", r.f64(), r.f64()
	case 92:
		e.Action, e.OldSize, e.Size, e.Millis = "lerp", r.f64(), r.f64(), int64(r.variable(64))
	case 93:
		e.Action, e.Size = "size", r.f64()
	case 94:
		e.Action, e.WarningTime = "warning_time", r.varint()
	case 95:
		e.Action, e.WarningDistance = "warning_distance", r.varint()
	}
	return s.publish(r, e)
}

func (s *session) waypoint(r *reader) error {
	e := Waypoint{Action: r.varint()}
	if r.bool() {
		e.UUID = r.uuid()
	} else {
		e.Name = r.str(32767)
	}
	e.Style = r.str(32767)
	if r.bool() {
		rgb := uint32(r.u8())<<16 | uint32(r.u8())<<8 | uint32(r.u8())
		e.Color = &rgb
	}
	e.Kind = r.varint()
	switch e.Kind {
	case 0:
	case 1:
		e.Pos = model.BlockPos{X: r.varint(), Y: r.varint(), Z: r.varint()}
	case 2:
		e.Pos.X, e.Pos.Z = r.varint(), r.varint()
	case 3:
		e.Angle = r.f32()
	default:
		return errInvalid
	}
	return s.publish(r, e)
}

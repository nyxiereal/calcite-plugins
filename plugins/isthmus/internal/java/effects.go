package java

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

// ID is zero based, or -1 for an inline sound.
type SoundRef struct {
	ID    int32
	Name  string
	Range *float32
}

// EntityID is -1 for a positional sound.
type Sound struct {
	SoundRef
	Source, EntityID int32
	Pos              model.Vec3
	Volume, Pitch    float32
	Seed             int64
}
type StopSound struct {
	Source int32
	Name   string
}
type LevelEvent struct {
	ID     int32
	Pos    model.BlockPos
	Data   int32
	Global bool
}

// Data contains the registry ID and options consumed by effects.DecodeParticle.
type Particles struct {
	Data                        []byte
	Pos, Dist, Speed            model.Vec3
	Count, Randomization        int32
	OverrideLimiter, AlwaysShow bool
}
type BlastParticle struct {
	Particle       []byte
	Scaling, Speed float32
	Weight         int32
}
type Explosion struct {
	Pos            model.Vec3
	Radius         float32
	BlockCount     int32
	Particle       []byte
	Sound          *SoundRef
	BlockParticles []BlastParticle
}

func init() {
	play.register((*session).sound, 119, 120)
	play.register((*session).stopSound, 122)
	play.register((*session).levelEvent, 48)
	play.register((*session).particles, 49)
	play.register((*session).explosion, 37)
}
func (r *reader) soundRef() SoundRef {
	ref := SoundRef{ID: r.varint() - 1}
	r.check(ref.ID >= -1)
	if ref.ID == -1 {
		ref.Name = r.str(32767)
		if r.bool() {
			v := r.f32()
			ref.Range = &v
		}
	}
	return ref
}
func (s *session) sound(r *reader) error {
	e := Sound{SoundRef: r.soundRef(), Source: r.varint(), EntityID: -1}
	if r.id == 119 {
		e.EntityID = r.varint()
	} else {
		e.Pos = model.Vec3{X: float64(r.i32()) / 8, Y: float64(r.i32()) / 8, Z: float64(r.i32()) / 8}
	}
	e.Volume, e.Pitch, e.Seed = r.f32(), r.f32(), r.i64()
	return s.publish(r, e)
}
func (s *session) stopSound(r *reader) error {
	flags := r.u8()
	e := StopSound{Source: -1}
	if flags&1 != 0 {
		e.Source = r.varint()
		r.check(e.Source >= 0 && e.Source < 11)
	}
	if flags&2 != 0 {
		e.Name = r.str(32767)
	}
	return s.publish(r, e)
}
func (s *session) levelEvent(r *reader) error {
	return s.publish(r, LevelEvent{r.i32(), r.blockPos(), r.i32(), r.bool()})
}
func (r *reader) particle() []byte {
	if r.err != nil {
		return nil
	}
	_, n, err := effects.DecodeParticle(r.b)
	r.check(err == nil && n > 0)
	return append([]byte(nil), r.take(n)...)
}
func (r *reader) vec32() model.Vec3 {
	return model.Vec3{X: float64(r.f32()), Y: float64(r.f32()), Z: float64(r.f32())}
}
func (s *session) particles(r *reader) error {
	e := Particles{Data: r.particle(), OverrideLimiter: r.bool(), AlwaysShow: r.bool(), Pos: r.vec(), Dist: r.vec32(), Speed: r.vec32(), Count: r.varint(), Randomization: r.varint()}
	r.check(e.Count >= 0 && e.Count <= 1<<20)
	return s.publish(r, e)
}
func (s *session) explosion(r *reader) error {
	e := Explosion{Pos: r.vec(), Radius: r.f32(), BlockCount: r.i32()}
	if r.bool() {
		e.Particle = r.particle()
	}
	if r.bool() {
		ref := r.soundRef()
		e.Sound = &ref
	}
	for range r.count(4096) {
		particle := BlastParticle{r.particle(), r.f32(), r.f32(), r.varint()}
		if r.err != nil {
			return r.err
		}
		e.BlockParticles = append(e.BlockParticles, particle)
	}
	return s.publish(r, e)
}

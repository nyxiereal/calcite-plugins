package java

import "github.com/google/uuid"

type Title struct {
	Action                string
	Text                  any
	FadeIn, Stay, FadeOut int32
}
type BossBar struct {
	ID                     uuid.UUID
	Action, Color, Overlay int32
	Title                  any
	Health                 float32
	Flags                  byte
}
type TabList struct{ Header, Footer any }
type Objective struct {
	Name   string
	Action byte
	Title  any
	Hearts bool
	Format *NumberFormat
}
type NumberFormat struct {
	Kind  int32
	Value any
}
type DisplayObjective struct {
	Slot int32
	Name string
}
type Score struct {
	Owner, Objective string
	Value            int32
	Display          any
	Format           *NumberFormat
	Reset            bool
}
type Team struct {
	Name                       string
	Action                     byte
	Title, Prefix, Suffix      any
	NameTags, Collision, Color int32
	Options                    byte
	Players                    []string
}
type MapData struct {
	ID                  int32
	Scale               byte
	Locked              bool
	Icons               []MapIcon
	X, Y, Width, Height byte
	Colors              []byte
}
type MapIcon struct {
	Type     int32
	X, Y     int8
	Rotation byte
	Name     any
}

func init() {
	play.register((*session).title, 15, 90, 115, 117, 118)
	play.register((*session).boss, 10)
	play.register((*session).tabList, 126)
	play.register((*session).objective, 109)
	play.register((*session).displayObjective, 101)
	play.register((*session).score, 81, 113)
	play.register((*session).team, 112)
	play.register((*session).mapData, 53)
}

func (s *session) title(r *reader) error {
	var e Title
	switch r.id {
	case 15:
		e.Action = "clear"
		if r.bool() {
			e.Action = "reset"
		}
	case 118:
		e.Action = "times"
		e.FadeIn, e.Stay, e.FadeOut = r.i32(), r.i32(), r.i32()
	default:
		e.Action = map[int32]string{90: "actionbar", 115: "subtitle", 117: "title"}[r.id]
		e.Text = r.componentValue()
	}
	return s.publish(r, e)
}
func (s *session) boss(r *reader) error {
	e := BossBar{ID: r.uuid(), Action: r.varint()}
	r.check(e.Action >= 0 && e.Action <= 5)
	if e.Action == 0 || e.Action == 3 {
		e.Title = r.componentValue()
	}
	if e.Action == 0 || e.Action == 2 {
		e.Health = r.f32()
	}
	if e.Action == 0 || e.Action == 4 {
		e.Color, e.Overlay = r.varint(), r.varint()
		r.check(e.Color >= 0 && e.Color < 7 && e.Overlay >= 0 && e.Overlay < 5)
	}
	if e.Action == 0 || e.Action == 5 {
		e.Flags = r.u8()
	}
	return s.publish(r, e)
}
func (s *session) tabList(r *reader) error {
	return s.publish(r, TabList{r.componentValue(), r.componentValue()})
}
func (r *reader) optionalComponent() any {
	if r.bool() {
		return r.componentValue()
	}
	return nil
}
func (r *reader) numberFormat() *NumberFormat {
	if !r.bool() {
		return nil
	}
	f := &NumberFormat{Kind: r.varint()}
	r.check(f.Kind >= 0 && f.Kind <= 2)
	if f.Kind != 0 {
		f.Value = r.componentValue()
	}
	return f
}
func (s *session) objective(r *reader) error {
	e := Objective{Name: r.str(32767), Action: r.u8()}
	r.check(e.Action <= 2)
	if e.Action != 1 {
		e.Title = r.componentValue()
		render := r.varint()
		r.check(render == 0 || render == 1)
		e.Hearts = render == 1
		e.Format = r.numberFormat()
	}
	return s.publish(r, e)
}
func (s *session) displayObjective(r *reader) error {
	return s.publish(r, DisplayObjective{r.varint(), r.str(32767)})
}
func (s *session) score(r *reader) error {
	e := Score{Owner: r.str(32767), Reset: r.id == 81}
	if !e.Reset || r.bool() {
		e.Objective = r.str(32767)
	}
	if !e.Reset {
		e.Value, e.Display, e.Format = r.varint(), r.optionalComponent(), r.numberFormat()
	}
	return s.publish(r, e)
}
func (r *reader) strings(limit int) []string {
	values := make([]string, r.count(limit))
	for i := range values {
		values[i] = r.str(32767)
		if r.err != nil {
			break
		}
	}
	return values
}
func (s *session) team(r *reader) error {
	e := Team{Name: r.str(32767), Action: r.u8(), Color: -1}
	r.check(e.Action <= 4)
	if e.Action == 0 || e.Action == 2 {
		e.Title, e.Prefix, e.Suffix = r.componentValue(), r.componentValue(), r.componentValue()
		e.NameTags, e.Collision = r.varint(), r.varint()
		if r.bool() {
			e.Color = r.varint()
		}
		e.Options = r.u8()
	}
	if e.Action == 0 || e.Action == 3 || e.Action == 4 {
		e.Players = r.strings(65536)
	}
	return s.publish(r, e)
}
func (s *session) mapData(r *reader) error {
	e := MapData{ID: r.varint(), Scale: r.u8(), Locked: r.bool()}
	if r.bool() {
		e.Icons = make([]MapIcon, r.count(16384))
		for i := range e.Icons {
			e.Icons[i] = MapIcon{r.varint(), int8(r.u8()), int8(r.u8()), r.u8(), r.optionalComponent()}
			if r.err != nil {
				return r.err
			}
		}
	}
	if e.Width = r.u8(); e.Width != 0 {
		e.Height, e.X, e.Y = r.u8(), r.u8(), r.u8()
		e.Colors = append([]byte(nil), r.blob(16384)...)
		r.check(int(e.X)+int(e.Width) <= 128 && int(e.Y)+int(e.Height) <= 128 && e.Height != 0 && len(e.Colors) == int(e.Width)*int(e.Height))
	}
	return s.publish(r, e)
}

package java

import "github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"

type AdvancementTab struct{ ID string }
type Advancements struct {
	Reset, Show bool
	Added       []Advancement
	Removed     []string
	Progress    map[string]map[string]*int64
}
type Advancement struct {
	ID, Parent   string
	Display      *AdvancementDisplay
	Requirements [][]string
	Telemetry    bool
	X, Y         float32
}
type AdvancementDisplay struct {
	Title, Description any
	Icon               items.Stack
	Frame              int32
	Background         string
	ShowToast, Hidden  bool
}
type Statistics struct{ Stats []Stat }
type Stat struct{ Kind, ID, Count int32 }

func init() {
	play.register((*session).statistics, 4)
	play.register((*session).advancementTab, 88)
	play.register((*session).advancements, 134)
}

func (s *session) statistics(r *reader) error {
	e := Statistics{Stats: make([]Stat, r.count(1<<18))}
	for i := range e.Stats {
		e.Stats[i] = Stat{r.varint(), r.varint(), r.varint()}
		if r.err != nil {
			return r.err
		}
	}
	return s.publish(r, e)
}
func (s *session) advancementTab(r *reader) error {
	var tab AdvancementTab
	if r.bool() {
		tab.ID = r.str(32767)
	}
	return s.publish(r, tab)
}

func (s *session) advancements(r *reader) error {
	e := Advancements{Reset: r.bool(), Added: make([]Advancement, r.count(32768))}
	left := 1 << 18
	for i := range e.Added {
		a := Advancement{ID: r.str(32767)}
		if r.bool() {
			a.Parent = r.str(32767)
		}
		if r.bool() {
			d := AdvancementDisplay{Title: r.componentValue(), Description: r.componentValue(), Icon: r.item(items.DecodeTemplate), Frame: r.varint()}
			flags := r.i32()
			if flags&1 != 0 {
				d.Background = r.str(32767)
			}
			d.ShowToast, d.Hidden = flags&2 != 0, flags&4 != 0
			a.Display = &d
		}
		for range r.count(min(left, 32768)) {
			left--
			group := r.strings(min(left, 32768))
			left -= len(group)
			a.Requirements = append(a.Requirements, group)
			if r.err != nil {
				return r.err
			}
		}
		a.Telemetry, a.X, a.Y = r.bool(), r.f32(), r.f32()
		if r.err != nil {
			return r.err
		}
		e.Added[i] = a
	}
	e.Removed = r.strings(32768)
	e.Progress = make(map[string]map[string]*int64)
	for range r.count(32768) {
		key := r.str(32767)
		criteria := make(map[string]*int64)
		for range r.count(min(left, 32768)) {
			left--
			name := r.str(32767)
			var date *int64
			if r.bool() {
				value := r.i64()
				date = &value
			}
			if r.err != nil {
				return r.err
			}
			criteria[name] = date
		}
		if r.err != nil {
			return r.err
		}
		e.Progress[key] = criteria
	}
	e.Show = r.bool()
	return s.publish(r, e)
}

func (c *Client) RequestStatistics() error { return c.send(packet{12, 1}) }

// AdvancementTab reports opening a tab, or closing the screen for an empty id.
func (c *Client) AdvancementTab(id string) error {
	if id == "" {
		return c.send(packet{51, 1})
	}
	if !validString(id, 32767) {
		return errInvalid
	}
	p := packet{51, 0}
	p.str(id)
	return c.send(p)
}

package java

type Dialog struct {
	Config, Clear bool
	ID            int32
	Data          any
}
type CodeOfConduct struct {
	Config bool
	Text   string
}
type ServerLinks struct {
	Config bool
	Links  []ServerLink
}
type ServerLink struct {
	Kind int32
	Name any
	URL  string
}
type CustomPayload struct {
	Config  bool
	Channel string
	Data    []byte
}

func init() {
	config.register((*session).payload, 1)
	play.register((*session).payload, 25)
	config.register((*session).links, 17)
	play.register((*session).links, 141)
	config.register((*session).dialog, 18, 19)
	play.register((*session).dialog, 143, 144)
}

func (s *session) payload(r *reader) error {
	e := CustomPayload{Config: s.phase == config, Channel: r.str(32767)}
	r.check(len(r.b) <= 1<<20)
	e.Data = append([]byte(nil), r.take(len(r.b))...)
	return s.publish(r, e)
}
func (s *session) links(r *reader) error {
	e := ServerLinks{Config: s.phase == config, Links: make([]ServerLink, r.count(1024))}
	for i := range e.Links {
		link := ServerLink{Kind: -1}
		if r.bool() {
			link.Kind = r.varint()
			if link.Kind < 0 || link.Kind > 9 {
				link.Kind = 0
			}
		} else {
			link.Name = r.componentValue()
		}
		link.URL = r.str(32767)
		if r.err != nil {
			return r.err
		}
		e.Links[i] = link
	}
	return s.publish(r, e)
}
func (s *session) dialog(r *reader) error {
	e := Dialog{Config: s.phase == config, Clear: r.id == 18 || r.id == 143, ID: -1}
	if !e.Clear {
		holder := r.varint()
		r.check(holder >= 0)
		e.ID = holder - 1
		if holder == 0 {
			e.Data = r.nbt(true)
		} else if holder > 0 && int(holder) <= len(s.dialogs) && s.dialogs[e.ID] != nil {
			data := s.dialogs[e.ID]
			nested := reader{b: data}
			e.Data = nested.nbt(true)
			if err := nested.done(); err != nil {
				return err
			}
			s.packetBytes += len(data)
			r.retained += nested.retained
		}
	}
	return s.publish(r, e)
}

func (c *Client) AcceptCodeOfConduct() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.configuring {
		return ErrNotPlaying
	}
	return c.write(packet{9})
}

func (c *Client) CustomClick(id string, payload map[string]any) error {
	if id == "" || !validString(id, 32767) {
		return errInvalid
	}
	tag := clickTag{budget: 32768}
	if payload == nil {
		tag.packet = packet{0}
	} else if !tag.write(payload, 0) || len(tag.packet) > 65536 {
		return errInvalid
	}
	p := packet{68}
	p.str(id)
	p.vi(int32(len(tag.packet)))
	p = append(p, tag.packet...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.configuring {
		p[0] = 8
	} else if !c.playing {
		return ErrNotPlaying
	}
	return c.write(p)
}

// CustomPayload sends a plugin message during play, without registering other channels.
func (c *Client) CustomPayload(channel string, data []byte) error {
	if channel == "" || !validString(channel, 32767) || len(data) > 32767 {
		return errInvalid
	}
	p := packet{22}
	p.str(channel)
	return c.send(append(p, data...))
}

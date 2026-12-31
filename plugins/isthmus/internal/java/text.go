package java

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

func init() {
	play.register((*session).chat, 34, 67, 125)
}

func (r *reader) plain(v any) string {
	if r.render != nil {
		return r.render(v)
	}
	return plain(v)
}
func (r *reader) component() string { return r.plain(r.componentValue()) }
func (r *reader) componentValue() any {
	r.deep = false
	v := r.nbt(true)
	if r.deep {
		return "[...]"
	}
	r.check(v != nil)
	return v
}

func (r *reader) loginReason(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	return r.plain(v)
}

func plain(v any) string {
	var out strings.Builder
	var render func(any, int)
	render = func(v any, depth int) {
		if depth >= 64 {
			out.WriteString("[...]")
			return
		}
		switch x := v.(type) {
		case string:
			out.WriteString(x)
		case int32:
			out.WriteString(strconv.Itoa(int(x)))
		case float64:
			out.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
		case []any:
			for _, e := range x {
				render(e, depth+1)
			}
		case map[string]any:
			if key, ok := x["translate"].(string); ok {
				args, _ := x["with"].([]any)
				switch {
				case key == "chat.type.text" && len(args) == 2:
					out.WriteByte('<')
					render(args[0], depth+1)
					out.WriteString("> ")
					render(args[1], depth+1)
				case key == "chat.type.announcement" && len(args) == 2:
					out.WriteByte('[')
					render(args[0], depth+1)
					out.WriteString("] ")
					render(args[1], depth+1)
				default:
					if fallback, ok := x["fallback"].(string); ok {
						key = fallback
					}
					out.WriteString(key)
					for _, arg := range args {
						out.WriteByte(' ')
						render(arg, depth+1)
					}
				}
			} else if value, ok := x[""]; ok {
				render(value, depth+1)
			} else {
				render(x["text"], depth+1)
			}
			render(x["extra"], depth+1)
		}
	}
	render(v, 0)
	return out.String()
}

func (s *session) chat(r *reader) error {
	id := r.id
	var e Chat
	var signature []byte
	filtered := false
	switch id {
	case 125:
		e.Component = r.componentValue()
		e.Overlay = r.bool()
	case 34, 67:
		if id == 67 {
			r.varint()
			r.uuid()
			r.varint()
			if r.bool() {
				signature = r.take(256)
			}
			e.Component = r.str(256)
			r.take(16)
			for range r.count(20) {
				if r.varint() == 0 {
					r.take(256)
				}
			}
			if r.bool() {
				e.Component = r.componentValue()
			}
			switch r.varint() {
			case 0:
			case 1:
				filtered = true
			case 2:
				r.blob(32)
				filtered = true
			default:
				return errInvalid
			}
		} else {
			e.Component = r.componentValue()
		}
		holder := r.varint()
		r.check(holder > 0)
		if names := s.registries.Names["minecraft:chat_type"]; holder > 0 && int(holder) <= len(names) {
			e.Type = names[holder-1]
		}
		e.SenderComponent = r.componentValue()
		e.Sender = r.plain(e.SenderComponent)
		if r.bool() {
			e.Target = r.componentValue()
		}
	}
	if err := r.done(); err != nil {
		return err
	}
	if signature != nil && !bytes.Equal(signature, s.lastSignature) {
		s.lastSignature = append(s.lastSignature[:0], signature...)
		if err := s.reply(r, packet{6, 1}); err != nil {
			return err
		}
	}
	// Never expose filtered text to a client without a compatible filter.
	if filtered {
		return nil
	}
	e.Text = r.plain(e.Component)
	return s.publish(r, e)
}

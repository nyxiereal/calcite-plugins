package java

import (
	"errors"
	"net"
)

func init() {
	login.register(cookie(4), 5)
	config.register(cookie(1), 0)
	play.register(cookie(21), 22)
	config.register((*session).storeCookie, 11)
	play.register((*session).storeCookie, 123)
	config.register((*session).reason, 2)
	play.register((*session).reason, 33)
	config.register((*session).transfer, 12)
	play.register((*session).transfer, 133)
	config.register(resourcePack(6), 9)
	play.register(resourcePack(50), 83)
	config.register(echo(4, 8), 4)
	play.register((*session).keepAlive, 46)
	config.register(echo(5, 4), 5)
	play.register(echo(45, 4), 63)
}

// Keepalives and pings return the same challenge under a serverbound ID.
func echo(response byte, n int) handler {
	return func(s *session, r *reader) error {
		return s.reply(r, append(packet{response}, r.take(n)...))
	}
}

func cookie(id byte) handler {
	return func(s *session, r *reader) error {
		key := r.str(32767)
		p := packet{id}
		p.str(key)
		if data, ok := s.cookies[key]; ok {
			p = append(p, 1)
			p.vi(int32(len(data)))
			p = append(p, data...)
		} else {
			p = append(p, 0)
		}
		return s.reply(r, p)
	}
}

func (s *session) storeCookie(r *reader) error {
	key := r.str(32767)
	data := r.blob(5120)
	if err := r.done(); err != nil {
		return err
	}
	if s.cookies == nil {
		s.cookies = make(map[string][]byte)
	}
	if _, ok := s.cookies[key]; !ok && len(s.cookies) >= 64 {
		return errors.New("too many Java cookies")
	}
	s.cookies[key] = append([]byte(nil), data...)
	return s.emit(Cookie{key, append([]byte(nil), data...)})
}

func resourcePack(id byte) handler {
	return func(s *session, r *reader) error {
		pack := r.uuid()
		r.str(32767)
		r.str(40)
		required := r.bool()
		var prompt string
		if r.bool() {
			prompt = r.component()
		}
		if err := r.done(); err != nil {
			return err
		}
		// Match Geyser's response sequence. The bridge never fetches a Java pack.
		actions := []byte{1}
		if required {
			actions = []byte{3, 4, 0}
		}
		for _, action := range actions {
			if err := s.reply(r, append(append(packet{id}, pack[:]...), action)); err != nil {
				return err
			}
		}
		return s.emit(ResourcePack{ID: pack, Required: required, Prompt: prompt})
	}
}

func copyCookies(src map[string][]byte) (map[string][]byte, error) {
	if len(src) > 64 {
		return nil, errInvalid
	}
	dst := make(map[string][]byte, len(src))
	for key, data := range src {
		if !validString(key, 32767) || len(data) > 5120 {
			return nil, errInvalid
		}
		dst[key] = append([]byte(nil), data...)
	}
	return dst, nil
}

func (s *session) transfer(r *reader) error {
	e := Transfer{Host: r.str(32767), Port: r.varint()}
	r.check(e.Host != "" && e.Port > 0 && e.Port <= 65535)
	for range r.count(256) {
		r.str(32767)
		r.str(32767)
	}
	var err error
	e.Cookies, err = copyCookies(s.cookies)
	if err != nil {
		return err
	}
	return s.publish(r, e)
}

func (s *session) reason(r *reader) error {
	reason := r.component()
	if err := r.done(); err != nil {
		return err
	}
	return s.disconnect(reason)
}

func (s *session) disconnect(reason string) error {
	if err := s.emit(Disconnect{Reason: reason, Phase: string(s.phase)}); err != nil {
		return err
	}
	return net.ErrClosed
}

type KeepAlive struct{ ID int64 }

func (s *session) keepAlive(r *reader) error {
	if s.forwardPing {
		return s.publish(r, KeepAlive{r.i64()})
	}
	return echo(28, 8)(s, r)
}

func (c *Client) KeepAlive(id int64) error {
	p := packet{28}
	p.long(id)
	return c.send(p)
}

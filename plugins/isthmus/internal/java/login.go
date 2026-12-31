package java

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func init() {
	login.register((*session).loginDisconnect, 0)
	login.register((*session).encryption, 1)
	login.register((*session).finishLogin, 2)
	login.register((*session).compression, 3)
	login.register((*session).query, 4)
	login.register((*session).applyOptions, 6)
}

func forward(secret string, identity model.Identity, version byte) packet {
	// Versions 2 and 3 include a Java chat key. Version 4 defers it to play.
	if version < 4 {
		version = 1
	} else {
		version = 4
	}
	data := packet{version}
	data.str(identity.Address)
	data = append(data, identity.UUID[:]...)
	data.str(identity.Name)
	data.vi(int32(len(identity.Properties)))
	for _, prop := range identity.Properties {
		data.str(prop.Name)
		data.str(prop.Value)
		data.bool(prop.Signature != "")
		if prop.Signature != "" {
			data.str(prop.Signature)
		}
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(data)
	return append(mac.Sum(nil), data...)
}

func (s *session) loginDisconnect(r *reader) error {
	reason := r.str(262144)
	if err := r.done(); err != nil {
		return err
	}
	return s.disconnect(r.loginReason(reason))
}

func (s *session) encryption(r *reader) error {
	return errors.New("expected Velocity forwarding, received encryption request")
}

func (s *session) finishLogin(r *reader) error {
	profileID, name := r.uuid(), r.profile().Name
	r.uuid() // Session ID
	options := r.u8()
	if err := r.done(); err != nil {
		return err
	}
	if !s.forwarded || profileID != s.identity.UUID || name != s.identity.Name {
		return errors.New("server did not confirm the forwarded identity")
	}
	if options & ^byte(2) != 0 || options == 2 && s.requested < 0 {
		return errors.New("unsupported Java login options")
	}
	if err := s.reply(r, packet{3}); err != nil {
		return err
	}
	// Protocol 779 activates compression only after the login acknowledgement.
	if options == 2 {
		s.threshold = s.requested
	}
	s.secret = ""
	return s.startConfig()
}

func (s *session) compression(r *reader) error {
	s.requested = int(r.varint())
	r.check(s.requested >= 0)
	return r.done()
}

func (s *session) query(r *reader) error {
	p := packet{2}
	p.vi(r.varint())
	channel := r.str(32767)
	if channel != "velocity:player_info" {
		r.check(len(r.b) <= 1<<20)
		r.take(len(r.b))
		return s.reply(r, append(p, 0))
	}
	version := r.u8()
	r.check(!s.forwarded && version > 0)
	if err := r.done(); err != nil {
		return err
	}
	s.forwarded = true
	return s.reply(r, append(append(p, 1), forward(s.secret, s.identity, version)...))
}

func (s *session) applyOptions(r *reader) error {
	flags := r.u8()
	if flags != 0 {
		return errors.New("unsupported deferred Java login options")
	}
	return s.reply(r, packet{5})
}

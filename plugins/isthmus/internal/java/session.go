package java

import (
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

// Only the reader goroutine owns the server's view of the session.
type session struct {
	*Client
	dialogs                  [][]byte
	lastSignature            []byte
	identity                 model.Identity
	secret                   string
	requested                int
	forwarded, forwardPing   bool
	manualChunkAck           bool
	phase                    phase
	cookies                  map[string][]byte
	dimensions               []model.Dimension
	registries               model.Registries
	registryBytes            int
	tagBytes                 int
	charges                  []int
	head, queued             int
	queuedBytes, packetBytes int
	clocks                   []string
	dimension                model.Dimension
	players                  map[uuid.UUID]PlayerInfo
	entities                 map[int32]PlayerMove
	mobs                     map[int32]bool
	flags                    map[int32]EntityFlags
	weather                  Weather
}

type phase string

const (
	login  phase = "login"
	config phase = "configuration"
	play   phase = "play"
)

type handler func(*session, *reader) error

// Each packet group registers its clientbound IDs from the 26.4.1 packets report.
var packets = map[phase]map[int32]handler{login: {}, config: {}, play: {}}

func (p phase) register(h handler, ids ...int32) {
	for _, id := range ids {
		if packets[p][id] != nil {
			panic("duplicate Java packet registration")
		}
		packets[p][id] = h
	}
}

func (s *session) handle(id int32, r *reader) error {
	if h := packets[s.phase][id]; h != nil {
		s.packetBytes = len(r.b)
		r.id = id
		return h(s, r)
	}
	return nil
}

func (s *session) publish(r *reader, e Event) error {
	if err := r.done(); err != nil {
		return err
	}
	// Kept NBT maps and lists can cost much more than their encoded bytes.
	s.packetBytes += r.retained * 32
	return s.emit(e)
}

func (s *session) reply(r *reader, p packet) error {
	if err := r.done(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(p)
}

package session

import (
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/effects"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type jukeboxes struct {
	next    uint64
	playing map[model.BlockPos]uint64
}

func (j *jukeboxes) stop(s *session, pos model.BlockPos) {
	if id := j.playing[pos]; id != 0 {
		delete(j.playing, pos)
		s.send(&packet.ClientboundUpdateSoundData{ServerSoundHandle: id, Update: p.SoundDataUpdate{Type: p.SoundDataUpdateStop}})
	}
}

func (j *jukeboxes) start(s *session, e java.LevelEvent) {
	regs := s.joined.Registries
	names := regs.Names["minecraft:jukebox_song"]
	if e.Data < 0 || int(e.Data) >= len(names) || len(j.playing) >= 512 {
		return
	}
	var song model.JukeboxSong
	if int(e.Data) < len(regs.Jukebox) {
		song = regs.Jukebox[e.Data]
	}
	name, vanilla := strings.CutPrefix(names[e.Data], "minecraft:")
	if song.Sound == "" && vanilla {
		song.Sound = "music_disc." + name
	}
	sound, ok := effects.LookupSound(-1, song.Sound)
	if !ok {
		return
	}
	pos := mgl32.Vec3{float32(e.Pos.X) + .5, float32(e.Pos.Y) + .5, float32(e.Pos.Z) + .5}
	pk := sound.Play(pos, 4, 1)
	if pk == nil {
		return
	}
	j.next++
	j.playing[e.Pos] = j.next
	pk.Handle = p.Option(j.next)
	s.send(pk, &packet.RecordStarted{Position: bedPos(e.Pos), Handle: j.next})
	if !vanilla {
		s.send(&packet.Text{TextType: packet.TextTypeJukeboxPopup, NeedsTranslation: true, Message: "record.nowPlaying", Parameters: []string{text.Clip(s.language.Plain(song.Description), 256)}})
	}
}

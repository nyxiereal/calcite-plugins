package java

import (
	"strconv"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func init() {
	play.register((*session).reconfigure, 121)
	config.register((*session).finishConfig, 3)
	config.register((*session).registry, 7)
	config.register((*session).tags, 14)
	play.register((*session).tags, 138)
	config.register((*session).knownPacks, 15)
	config.register((*session).conduct, 20)
}

func (s *session) startConfig() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playing = false
	if s.phase == play {
		if err := s.write(packet{16}); err != nil {
			return err
		}
	}
	s.phase = config
	s.configuring = true
	s.dialogs = nil
	s.dimensions = nil
	s.registries = model.Registries{}
	s.registryBytes = 0
	s.tagBytes = 0
	s.lastSignature = nil
	s.clocks = nil
	s.entities = nil
	s.players = nil
	return s.write(append(packet{0}, s.settings...))
}

func (s *session) reconfigure(r *reader) error {
	if err := r.done(); err != nil {
		return err
	}
	if err := s.startConfig(); err != nil {
		return err
	}
	return s.emit(Reconfiguring{})
}

func (s *session) finishConfig(r *reader) error {
	if err := r.done(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write(packet{3}); err != nil {
		return err
	}
	s.phase = play
	s.configuring = false
	return nil
}

func (s *session) knownPacks(r *reader) error {
	for range r.count(1024) {
		r.str(32767)
		r.str(32767)
		r.str(32767)
	}
	// Ask for all registry data, including the built-in dimension types.
	return s.reply(r, packet{7, 0})
}

func (s *session) conduct(r *reader) error {
	return s.publish(r, CodeOfConduct{Config: true, Text: r.str(32767)})
}

func (s *session) registry(r *reader) error {
	name := r.str(32767)
	n := r.count(65536)
	if s.registries.Names == nil {
		s.registries.Names = make(map[string][]string)
	}
	if _, exists := s.registries.Names[name]; exists || len(s.registries.Names) >= 512 {
		return errInvalid
	}
	if (name == "minecraft:dimension_type" || name == "minecraft:world_clock") && n > 1024 {
		return errInvalid
	}
	names := make([]string, n)
	if name == "minecraft:jukebox_song" {
		s.registries.Jukebox = make([]model.JukeboxSong, n)
		s.registryBytes += n * 32
	}
	if name == "minecraft:dialog" {
		s.dialogs = make([][]byte, n)
	}
	s.registryBytes += len(name) + n*16
	for i := range n {
		if r.err != nil {
			return r.err
		}
		names[i] = r.str(32767)
		s.registryBytes += len(names[i])
		if s.registryBytes > 8<<20 {
			return errInvalid
		}
		present := r.bool()
		if name == "minecraft:dimension_type" {
			r.check(present)
			fields, _ := r.nbt(true).(map[string]any)
			y, ok := fields["min_y"].(int32)
			height, _ := fields["height"].(int32)
			r.check(ok && y >= -2048 && y <= 2032 && y%16 == 0 && height >= 16 && height <= 4096 && height%16 == 0 && height+y <= 2048)
			skybox, ok := fields["skybox"].(string)
			if !ok {
				skybox = "overworld"
			}
			r.check(skybox == "overworld" || skybox == "none" || skybox == "end")
			if skybox == "overworld" {
				bounds := &s.registries.Overworld
				bounds.MinY = min(bounds.MinY, y)
				bounds.MaxY = max(bounds.MaxY, y+height)
			}
			s.dimensions = append(s.dimensions, model.Dimension{MinY: y, Height: height, Skybox: skybox})
		} else if name == "minecraft:worldgen/biome" && present && len(s.registries.Climates) < 512 && !strings.HasPrefix(names[i], "minecraft:") {
			fields, _ := r.nbt(true).(map[string]any)
			if c, ok := biomeClimate(fields); ok {
				if s.registries.Climates == nil {
					s.registries.Climates = make(map[uint32]model.BiomeClimate)
				}
				s.registries.Climates[uint32(i)] = c
				s.registryBytes += 48
				if s.registryBytes > 8<<20 {
					return errInvalid
				}
			}
		} else if name == "minecraft:jukebox_song" && present {
			before, kept := len(r.b), r.retained
			fields, _ := r.nbt(true).(map[string]any)
			s.registryBytes += before - len(r.b) + (r.retained-kept)*32
			if r.deep || s.registryBytes > 8<<20 {
				return errInvalid
			}
			sound, _ := fields["sound_event"].(string)
			if inline, ok := fields["sound_event"].(map[string]any); ok {
				sound, _ = inline["sound_id"].(string)
			}
			s.registries.Jukebox[i] = model.JukeboxSong{Sound: sound, Description: fields["description"]}
		} else if present {
			before := r.b
			r.nbt(false)
			if name == "minecraft:dialog" {
				size := len(before) - len(r.b)
				s.registryBytes += size
				if s.registryBytes > 8<<20 {
					return errInvalid
				}
				s.dialogs[i] = append([]byte(nil), before[:size]...)
			}
		}
	}
	if err := r.done(); err != nil {
		return err
	}
	s.registries.Names[name] = names
	switch name {
	case "minecraft:worldgen/biome":
		s.registries.Biomes = names
	case "minecraft:world_clock":
		s.clocks = names
	}
	return nil
}

type Tags struct{ Tags map[string]map[string][]int32 }

func (s *session) tags(r *reader) error {
	sets := make(map[string]map[string][]int32)
	left, ids := 65536, 1<<20
	for range r.count(512) {
		name := r.str(32767)
		if _, exists := sets[name]; exists {
			return errInvalid
		}
		group := make(map[string][]int32)
		sets[name] = group
		for range r.count(left) {
			left--
			tag := r.str(32767)
			if _, exists := group[tag]; exists {
				return errInvalid
			}
			entries := r.ints(ids)
			ids -= len(entries)
			for _, id := range entries {
				if id < 0 {
					return errInvalid
				}
			}
			group[tag] = entries
		}
	}
	if err := r.done(); err != nil {
		return err
	}
	s.tagBytes = s.packetBytes * 4
	s.registries.Tags = sets
	if s.phase == play {
		return s.emit(Tags{Tags: sets})
	}
	return nil
}

func biomeClimate(fields map[string]any) (model.BiomeClimate, bool) {
	temp, tok := fields["temperature"].(float32)
	rainfall, dok := fields["downfall"].(float32)
	rain, rok := fields["has_precipitation"].(int32)
	if !tok || !dok || !rok || !(temp >= -10 && temp <= 10 && rainfall >= 0 && rainfall <= 1) {
		return model.BiomeClimate{}, false
	}
	c := model.BiomeClimate{Temperature: temp, Downfall: rainfall, Rain: rain != 0}
	effects, _ := fields["effects"].(map[string]any)
	colour, _ := effects["water_color"].(string)
	if len(colour) == 7 && colour[0] == '#' {
		if rgb, err := strconv.ParseUint(colour[1:], 16, 24); err == nil {
			c.Water = int32(rgb | 0xff000000)
		}
	}
	return c, true
}

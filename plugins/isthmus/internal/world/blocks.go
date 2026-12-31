// Package world translates Java 779 world data into Bedrock 2259 packets.
package world

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"

	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// UseBlockNetworkIDHashes must also be set on GameData for StartGame.
// Set it to false to use Dragonfly's sequential vanilla palette throughout.
const UseBlockNetworkIDHashes = true

// StartGameBlocks returns the vanilla data-driven blocks for GameData.CustomBlocks.
// The component maps belong to Dragonfly and must be treated as read-only.
func StartGameBlocks() []protocol.BlockEntry {
	blocks := dragonfly.DataDrivenBlocks()
	entries := make([]protocol.BlockEntry, len(blocks))
	for i, b := range blocks {
		entries[i] = protocol.BlockEntry{Name: b.Name, Properties: b.Components}
	}
	return entries
}

//go:generate ../../tools/mappings/generate.sh
//go:embed states.bin.gz
var compressed []byte

type state struct {
	rid   uint16
	flags byte
	actor uint16
}

var (
	hashes [paletteCount]uint32
	states [stateCount]state
)

func init() {
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		panic(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		panic(err)
	}
	if len(data) != 4*paletteCount+3*stateCount {
		panic("invalid world mapping size")
	}
	for i := range hashes {
		hashes[i] = binary.LittleEndian.Uint32(data)
		data = data[4:]
	}
	for i := range states {
		rid := binary.LittleEndian.Uint16(data)
		if rid >= paletteCount {
			panic("invalid block runtime ID")
		}
		states[i] = state{rid: rid, flags: data[2]}
		data = data[3:]
	}
}

func lookup(id uint32) state {
	if id >= stateCount {
		return state{rid: fallbackID, flags: byte(Solid)}
	}
	return states[id]
}

func (s state) wet() bool { return s.flags&4 != 0 }

type Material byte

const (
	Air Material = iota
	Liquid
	Solid
)

// Collision classifies blocks by their Java collision shape. Air includes
// passable plants. A waterlogged solid still supports a player.
func Collision(javaID uint32) Material { return Material(lookup(javaID).flags & 3) }

type networkMode bool

const mode = networkMode(UseBlockNetworkIDHashes)

func (m networkMode) id(rid uint16) uint32 {
	if m {
		return hashes[rid]
	}
	return uint32(rid)
}

func (m networkMode) air() uint32   { return m.id(states[0].rid) }
func (m networkMode) water() uint32 { return m.id(states[89].rid) }

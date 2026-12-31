// Package data describes the generated world tables shared with tools/mappings.
package data

type Table struct {
	States       []State
	Shapes       [][]Box
	Profiles     []Profile
	Tools        []string
	Rules        [][]float32
	Actors       []Actor
	Types, Names []string
	Blocks       map[string]Block
}

type State struct{ Collision, Outline, Profile, Actor, BlockID uint16 }

// Box holds min X,Y,Z followed by max X,Y,Z in local block coordinates.
type Box [6]float64

type Profile struct {
	Push                 string
	Hardness             float32
	Requires             bool
	Rule                 uint16
	Sounds               Sounds
	Use, Build           bool
	Horizontal, Vertical float64
}

type Sounds struct{ Group, Place, Break, Step string }

type Actor struct {
	Type       int
	Kind, Name string
	Props      map[string]string
}

// Block stores Java's property strides for moving block NBT.
type Block struct {
	Base, Default uint32
	Values        map[string]map[string]uint32
}

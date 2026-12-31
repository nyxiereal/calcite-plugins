// Package data defines the derived lookup tables shared by tools/items and items.
package data

type Table struct {
	Items                                       []Mapping
	Registry                                    []Entry
	Components, Blocks, Menus, Potions, Effects []string
	Brewing                                     [][5]int
	Groups                                      []Group
	Creative                                    []Variant
}
type Mapping struct {
	Name  string
	Index int
	Meta  uint32
	RID   uint16
	Hash  uint32
	Max   int32
}
type Entry struct {
	Name           string
	ID             int16
	Version        int32
	ComponentBased bool
}
type Group struct {
	Name     string
	Category byte
}
type Variant struct {
	Java               int32
	Index, Group       int
	Meta               uint32
	RID                uint16
	Hash               uint32
	Enchantment, Level int16
	Banner, Color      int32
	Firework           byte
}

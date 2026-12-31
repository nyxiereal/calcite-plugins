package java

type Commands struct {
	Nodes []CommandNode
	Root  int32
}
type CommandNode struct {
	Kind                   byte
	Name, Parser           string
	Children               []int32
	Executable, Restricted bool
	Redirect               int32 // -1 when absent
	Min, Max               *float64
	Flags                  byte
	Context                int32
	Pattern                string
	PatternError           any
	Registry, Suggestions  string
	Literals               []string
}
type CommandSuggestions struct {
	Request, Start, Length int32
	Entries                []Suggestion
}
type Suggestion struct {
	Text    string
	Tooltip any
}

func init() {
	play.register((*session).commands, 17)
	config.register((*session).commands, 21)
	play.register((*session).suggestions, 16)
}

// Protocol 779 registries.json, in protocol ID order.
var parsers = [...]string{
	"minecraft:angle",
	"minecraft:block_pos",
	"minecraft:block_predicate",
	"minecraft:block_state",
	"minecraft:bool",
	"minecraft:column_pos",
	"minecraft:component",
	"minecraft:context_float_provider",
	"minecraft:context_int_provider",
	"minecraft:dialog",
	"minecraft:dimension",
	"minecraft:double",
	"minecraft:entity",
	"minecraft:entity_anchor",
	"minecraft:feature",
	"minecraft:float",
	"minecraft:float_range",
	"minecraft:function",
	"minecraft:game_profile",
	"minecraft:gamemode",
	"minecraft:greedy_string",
	"minecraft:heightmap",
	"minecraft:hex_color",
	"minecraft:int_range",
	"minecraft:integer",
	"minecraft:item_predicate",
	"minecraft:item_slot",
	"minecraft:item_slots",
	"minecraft:item_stack",
	"minecraft:long",
	"minecraft:loot_modifier",
	"minecraft:loot_predicate",
	"minecraft:loot_table",
	"minecraft:message",
	"minecraft:nbt_compound_tag",
	"minecraft:nbt_path",
	"minecraft:nbt_tag",
	"minecraft:objective",
	"minecraft:objective_criteria",
	"minecraft:operation",
	"minecraft:particle",
	"minecraft:pattern",
	"minecraft:quoted_string",
	"minecraft:resource",
	"minecraft:resource_location",
	"minecraft:resource_or_tag",
	"minecraft:resource_selector",
	"minecraft:rotation",
	"minecraft:score_holder",
	"minecraft:scoreboard_slot",
	"minecraft:slot_source",
	"minecraft:style",
	"minecraft:swing_animation",
	"minecraft:swizzle",
	"minecraft:team",
	"minecraft:team_color",
	"minecraft:template_mirror",
	"minecraft:template_rotation",
	"minecraft:time",
	"minecraft:uuid",
	"minecraft:vec2",
	"minecraft:vec3",
	"minecraft:word",
}
var suggestions = [...]string{
	"minecraft:ask_server",
	"minecraft:available_sounds",
	"minecraft:summonable_entities",
	"minecraft:post_effects",
	"minecraft:literal",
}

func (s *session) commands(r *reader) error {
	count := r.count(65536)
	e := Commands{Nodes: make([]CommandNode, count)}
	edges := 1 << 20
	for i := range e.Nodes {
		flags := r.u8()
		node := CommandNode{Kind: flags & 3, Executable: flags&4 != 0, Restricted: flags&32 != 0, Redirect: -1, Children: r.ints(min(edges, count))}
		edges -= len(node.Children)
		for _, child := range node.Children {
			r.check(child >= 0 && int(child) < count)
		}
		if flags&8 != 0 {
			node.Redirect = r.varint()
			r.check(node.Redirect >= 0 && int(node.Redirect) < count)
		}
		switch node.Kind {
		case 0:
		case 1:
			node.Name = r.str(32767)
		case 2:
			node.Name = r.str(32767)
			r.argument(&node)
			if flags&16 != 0 {
				id := r.varint()
				if id < 0 || int(id) >= len(suggestions) {
					return errInvalid
				}
				node.Suggestions = suggestions[id]
				if id == 4 {
					node.Literals = r.strings(min(edges, 65536))
					edges -= len(node.Literals)
				}
			}
		default:
			return errInvalid
		}
		if r.err != nil {
			return r.err
		}
		e.Nodes[i] = node
	}
	e.Root = r.varint()
	r.check(e.Root >= 0 && int(e.Root) < count && e.Nodes[e.Root].Kind == 0)
	return s.publish(r, e)
}

func (r *reader) argument(n *CommandNode) {
	id := r.varint()
	if id < 0 || int(id) >= len(parsers) {
		r.check(false)
		return
	}
	n.Parser = parsers[id]
	switch id {
	case 11, 15, 24, 29, 58:
		n.Flags = r.u8()
		if n.Flags&1 != 0 {
			n.Min = r.bound(id)
		}
		if n.Flags&2 != 0 {
			n.Max = r.bound(id)
		}
	case 12, 48, 60, 61:
		n.Flags = r.u8()
	case 7, 8, 30, 31, 32, 50:
		n.Context = r.varint()
	case 41:
		n.Pattern, n.PatternError = r.str(32767), r.optionalComponent()
	case 43, 45, 46:
		n.Registry = r.str(32767)
	}
}

func (r *reader) bound(id int32) *float64 {
	var v float64
	switch id {
	case 11:
		v = r.f64()
	case 15:
		v = float64(r.f32())
	case 29:
		v = float64(r.i64())
	default:
		v = float64(r.i32())
	}
	return &v
}

func (s *session) suggestions(r *reader) error {
	e := CommandSuggestions{Request: r.varint(), Start: r.varint(), Length: r.varint(), Entries: make([]Suggestion, r.count(65536))}
	r.check(e.Start >= 0 && e.Start <= 32500 && e.Length >= 0 && e.Length <= 32500-e.Start)
	for i := range e.Entries {
		e.Entries[i] = Suggestion{r.str(32767), r.optionalComponent()}
		if r.err != nil {
			return r.err
		}
	}
	return s.publish(r, e)
}

func (c *Client) CommandSuggestion(request int32, command string) error {
	if !validString(command, 32500) {
		return errInvalid
	}
	p := packet{15}
	p.vi(request)
	p.str(command)
	return c.send(p)
}

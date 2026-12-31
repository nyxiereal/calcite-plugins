package session

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var localCommands = []string{"settings", "statistics", "advancements", "offhand", "ping", "players", "links"}

func init() {
	register(func(s *session) {
		var commands *packet.AvailableCommands
		on(s, func(e java.Commands) {
			commands = availableCommands(e)
			if s.ready {
				s.send(commands)
			}
		})
		on(s, func(java.Reconfiguring) { commands = nil })
		on(s, func(spawned) {
			if commands == nil {
				commands = availableCommands(java.Commands{})
			}
			s.send(commands)
		})
	})
}

type commandBuilder struct {
	packet.AvailableCommands
	values                  map[string]uint32
	enums                   map[string]uint32
	nodes                   []java.CommandNode
	visits, params, indices int
}

func validToken(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_:.+-", r)) {
			return false
		}
	}
	return true
}

func (c *commandBuilder) enum(values []string) uint32 {
	if len(values) == 0 || len(values) > 64 {
		return protocol.CommandArgValid | protocol.CommandArgTypeString
	}
	for _, v := range values {
		if !validToken(v) {
			return protocol.CommandArgValid | protocol.CommandArgTypeString
		}
	}
	key := strings.Join(values, " ")
	if index, ok := c.enums[key]; ok {
		return index
	}
	if len(c.Enums) >= 512 || c.indices+len(values) > 2048 || len(c.EnumValues)+len(values) > 1024 {
		return protocol.CommandArgValid | protocol.CommandArgTypeString
	}
	e := protocol.CommandEnum{Type: "isthmus_" + strconv.Itoa(len(c.Enums))}
	for _, v := range values {
		i, ok := c.values[v]
		if !ok {
			i = uint32(len(c.EnumValues))
			c.values[v] = i
			c.EnumValues = append(c.EnumValues, v)
		}
		if !slices.Contains(e.ValueIndices, i) {
			e.ValueIndices = append(e.ValueIndices, i)
		}
	}
	if len(e.ValueIndices) == 0 {
		return protocol.CommandArgValid | protocol.CommandArgTypeString
	}
	index := uint32(len(c.Enums)) | protocol.CommandArgValid | protocol.CommandArgEnum
	c.indices += len(e.ValueIndices)
	c.enums[key] = index
	c.Enums = append(c.Enums, e)
	return index
}

func (c *commandBuilder) arg(n java.CommandNode) uint32 {
	if n.Kind == 1 {
		return c.enum([]string{n.Name})
	}
	if len(n.Literals) > 0 {
		return c.enum(n.Literals)
	}
	var kind uint32
	switch n.Parser {
	case "minecraft:bool":
		return c.enum([]string{"true", "false"})
	case "minecraft:integer", "minecraft:long", "minecraft:time":
		kind = protocol.CommandArgTypeInt
	case "minecraft:double", "minecraft:float", "minecraft:angle":
		kind = protocol.CommandArgTypeFloat
	case "minecraft:entity", "minecraft:game_profile", "minecraft:score_holder":
		kind = protocol.CommandArgTypeTarget
	case "minecraft:vec3":
		kind = protocol.CommandArgTypePosition
	case "minecraft:block_pos":
		kind = protocol.CommandArgTypeBlockPosition
	case "minecraft:greedy_string", "minecraft:message", "minecraft:component", "minecraft:style", "minecraft:nbt_tag", "minecraft:nbt_compound_tag":
		kind = protocol.CommandArgTypeRawText
	case "minecraft:operation":
		kind = protocol.CommandArgTypeOperator
	case "minecraft:gamemode":
		return c.enum([]string{"survival", "creative", "adventure", "spectator"})
	default:
		kind = protocol.CommandArgTypeString
	}
	return kind | protocol.CommandArgValid
}

// Java has already pruned inaccessible commands. Never infer more roots from redirects.
func availableCommands(e java.Commands) *packet.AvailableCommands {
	c := commandBuilder{nodes: e.Nodes, values: map[string]uint32{}, enums: map[string]uint32{}}
	local := protocol.CommandParameter{Name: "action", Type: c.enum(localCommands), Optional: true}
	c.Commands = []protocol.Command{{
		Name: "isthmus", Description: "Bedrock settings and player tools", AliasesOffset: math.MaxUint32,
		Overloads: []protocol.CommandOverload{{Parameters: []protocol.CommandParameter{local}}},
	}}
	if e.Root < 0 || int(e.Root) >= len(e.Nodes) || e.Nodes[e.Root].Kind != 0 {
		return &c.AvailableCommands
	}
	seen := map[string]bool{"isthmus": true}
	for i, id := range e.Nodes[e.Root].Children {
		if i >= 1024 || len(c.Commands) >= 256 {
			break
		}
		if id < 0 || int(id) >= len(e.Nodes) {
			continue
		}
		n := e.Nodes[id]
		if n.Kind != 1 || !validToken(n.Name) {
			continue
		}
		name := strings.ToLower(n.Name)
		if seen[name] {
			continue
		}
		seen[name] = true
		cmd := protocol.Command{Name: name, Description: "/" + n.Name, AliasesOffset: math.MaxUint32}
		c.walk(&cmd, id, nil, nil)
		if len(cmd.Overloads) == 0 {
			cmd.Overloads = []protocol.CommandOverload{{Parameters: []protocol.CommandParameter{{Name: "arguments", Type: protocol.CommandArgValid | protocol.CommandArgTypeRawText, Optional: true}}}}
		}
		c.Commands = append(c.Commands, cmd)
	}
	return &c.AvailableCommands
}

// Bound total work as well as output. A small graph can describe exponentially many paths.
func (c *commandBuilder) walk(cmd *protocol.Command, id int32, path []int32, args []protocol.CommandParameter) {
	if c.visits >= 4096 || len(path) >= 12 || len(cmd.Overloads) >= 16 || c.params+len(args) > 1024 || id < 0 || int(id) >= len(c.nodes) || slices.Contains(path, id) {
		return
	}
	c.visits++
	n := c.nodes[id]
	path = append(path, id)
	if n.Redirect >= 0 {
		c.walk(cmd, n.Redirect, path, args)
		return
	}
	if len(n.Children) == 0 {
		if n.Executable {
			cmd.Overloads = append(cmd.Overloads, protocol.CommandOverload{Parameters: slices.Clone(args)})
			c.params += len(args)
		}
		return
	}
	for i, next := range n.Children {
		if i >= 64 || len(cmd.Overloads) >= 16 || c.visits >= 4096 {
			break
		}
		if next < 0 || int(next) >= len(c.nodes) || slices.Contains(path, next) {
			continue
		}
		child := c.nodes[next]
		if child.Kind != 1 && child.Kind != 2 || !validToken(child.Name) {
			continue
		}
		p := protocol.CommandParameter{Name: child.Name, Type: c.arg(child), Optional: n.Executable}
		if len(args) > 0 && args[len(args)-1].Optional {
			p.Optional = true
		}
		c.walk(cmd, next, path, append(args, p))
	}
}

package session

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestCommandGraph(t *testing.T) {
	tree := java.Commands{Nodes: []java.CommandNode{
		{Children: []int32{1, 1, 4, 5}, Redirect: -1},
		{Kind: 1, Name: "test", Children: []int32{2}, Redirect: -1},
		{Kind: 1, Name: "set", Executable: true, Children: []int32{3}, Redirect: -1},
		{Kind: 2, Name: "count", Parser: "minecraft:integer", Executable: true, Redirect: -1},
		{Kind: 1, Name: "alias", Redirect: 1},
		{Kind: 1, Name: "invalid name", Redirect: -1},
		{Kind: 1, Name: "hidden", Executable: true, Redirect: -1},
	}}
	p := availableCommands(tree)
	if len(p.Commands) != 3 {
		t.Fatal(p.Commands)
	}
	for _, cmd := range p.Commands[1:] {
		args := cmd.Overloads[0].Parameters
		if len(args) != 2 || args[0].Type&protocol.CommandArgEnum == 0 || args[0].Optional || !args[1].Optional || args[1].Type != protocol.CommandArgValid|protocol.CommandArgTypeInt {
			t.Fatal(args)
		}
	}
}

func FuzzCommandGraph(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 0, 3, 1, 2})
	f.Fuzz(func(t *testing.T, data []byte) {
		nodes := make([]java.CommandNode, min(len(data), 512)+1)
		nodes[0].Redirect = -1
		for i := 1; i < len(nodes); i++ {
			n := int32(data[i-1])
			nodes[i] = java.CommandNode{Kind: 1, Name: string(rune(65 + n%26)), Children: []int32{n, n - 1, n + 1, int32(i + 1)}, Redirect: -1, Executable: true}
			if n&4 != 0 {
				nodes[i].Redirect = n
			}
			nodes[0].Children = append(nodes[0].Children, int32(i))
		}
		p := availableCommands(java.Commands{Nodes: nodes})
		var b bytes.Buffer
		p.Marshal(protocol.NewWriter(&b, 0))
		if b.Len() > 256<<10 || len(p.Commands) > 256 || len(p.Enums) > 512 {
			t.Fatal("oversized command tree")
		}
		for _, cmd := range p.Commands {
			if len(cmd.Overloads) > 16 {
				t.Fatal("overloads")
			}
		}
	})
}

func TestCommandLimits(t *testing.T) {
	tree := java.Commands{Nodes: []java.CommandNode{{Redirect: -1}}}
	for i := range 1100 {
		id := int32(len(tree.Nodes))
		tree.Nodes[0].Children = append(tree.Nodes[0].Children, id)
		name := strings.Repeat("x", 60) + strconv.Itoa(i)
		tree.Nodes = append(tree.Nodes, java.CommandNode{Kind: 1, Name: name, Redirect: -1, Children: []int32{id + 1}},
			java.CommandNode{Kind: 2, Name: name, Redirect: -1, Executable: true, Literals: []string{name}})
	}
	p := availableCommands(tree)
	if len(p.Commands) != 256 {
		t.Fatal(len(p.Commands))
	}
	var b bytes.Buffer
	p.Marshal(protocol.NewWriter(&b, 0))
	if b.Len() > 256<<10 {
		t.Fatal(b.Len())
	}
}

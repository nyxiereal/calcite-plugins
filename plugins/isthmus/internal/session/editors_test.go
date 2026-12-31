package session

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestEditorAccess(t *testing.T) {
	s := testBlocks().session
	s.handlers = make(map[reflect.Type][]func(any))
	a := newActors(s)
	a.installEditors()
	var opened []*packet.ContainerOpen
	rules := bedrockRules{t: t, creative: true}
	s.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		opened = append(opened, pk.(*packet.ContainerOpen))
		return nil
	}
	set := func(name string) {
		id, ok := world.DefaultState("minecraft:" + name)
		if !ok {
			t.Fatal(name)
		}
		s.terrain.set(model.BlockChange{State: id}, 0)
	}
	set("structure_block")
	s.dispatch(blockUsed{})
	s.joined.GameMode = 1
	s.dispatch(blockUsed{})
	s.permissions.level = 2
	s.dead = true
	s.dispatch(blockUsed{})
	s.dead = false
	s.pos.Pos.Z = 20
	s.dispatch(blockUsed{})
	s.pos.Pos.Z = .5
	set("stone")
	s.dispatch(blockUsed{})
	s.dispatch(&packet.StructureBlockUpdate{})
	if len(opened) != 0 {
		t.Fatal("opened an editor without access")
	}
	set("jigsaw")
	s.dispatch(blockUsed{})
	set("structure_block")
	s.dispatch(blockUsed{})
	set("repeating_command_block")
	s.dispatch(blockUsed{})
	if len(opened) != 2 || opened[0].ContainerType != protocol.ContainerTypeJigsawEditor || opened[1].ContainerType != protocol.ContainerTypeStructureEditor {
		t.Fatal(opened)
	}
	s.dispatch(java.BlockEntityUpdate{})
	s.dispatch(java.BlockEntityUpdate{})
	if len(opened) != 3 || opened[2].ContainerType != protocol.ContainerTypeCommandBlock {
		t.Fatal("opened before Java reply or reopened editor")
	}
}

func TestStructureEditor(t *testing.T) {
	b := protocol.StructureSettings{Size: protocol.BlockPos{8, 5, 4}, Offset: protocol.BlockPos{-3, 2, -7}, Mirror: 1, Rotation: 1, Integrity: 1}
	p := &packet.StructureBlockUpdate{StructureBlockType: packet.StructureBlockLoad, Settings: b}
	e, ok := structureEdit(p)
	if !ok || e.Offset != (model.BlockPos{Y: 2}) || e.Action != 0 || e.Mode != 1 || e.Mirror != 2 {
		t.Fatal(e)
	}
	p.ShouldTrigger = true
	if e, ok = structureEdit(p); !ok || e.Action != 2 {
		t.Fatal("ignored explicit load")
	}
	p.Settings.Size[0] = 49
	if _, ok = structureEdit(p); ok {
		t.Fatal("oversized structure")
	}
	tag := map[string]any{"xStructureSize": int32(8), "yStructureSize": int32(5), "zStructureSize": int32(4)}
	template := structurePreview(tag)
	if template == nil || structurePreview(nil) != nil {
		t.Fatal("preview")
	}
	var buf bytes.Buffer
	response := &packet.StructureTemplateDataResponse{Success: true, ResponseType: packet.StructureTemplateResponseQuery, StructureTemplate: template, StructureName: "sample"}
	response.Marshal(protocol.NewWriter(&buf, 0))
	var got packet.StructureTemplateDataResponse
	got.Marshal(protocol.NewReader(&buf, 0, true))
	if !got.Success || got.StructureName != "sample" || len(got.StructureTemplate) != 4 || buf.Len() != 0 {
		t.Fatal(got)
	}
}

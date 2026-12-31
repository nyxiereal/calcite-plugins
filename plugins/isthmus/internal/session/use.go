package session

import (
	"math"
	"strings"

	"github.com/df-mc/dragonfly/server/item"
	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type blockUsed struct {
	hit   java.BlockHit
	state uint32
	hand  int32
}

func (a *blockActions) useOn(hand int32, hit java.BlockHit, state uint32) {
	a.inventory.takeBook = false
	a.forward(a.java.UseItemOn(hand, a.next(), hit))
	a.dispatch(blockUsed{hit, state, hand})
}

type interaction struct {
	tick uint64
	pos  model.BlockPos
	face int32
	hand byte
	slot int32
}
type activeUse struct {
	item   int32
	hand   byte
	slot   int32
	shield bool
}

func (a *blockActions) transaction(pk *packet.InventoryTransaction) {
	switch u := pk.TransactionData.(type) {
	case *p.UseItemTransactionData:
		a.use(*u, a.pos.Rotation)
	case *p.ReleaseItemTransactionData:
		if a.using.item != 0 && u.Hand == a.using.hand && u.HotBarSlot == a.using.slot && finiteClick(u.HeadPosition) {
			a.release(java.ReleaseUse)
		}
	}
}

func (a *blockActions) release(action int32) {
	if a.using.item == 0 {
		return
	}
	a.forward(a.java.Dig(action, model.BlockPos{}, 0, a.next()))
	a.using = activeUse{}
}

func (a *blockActions) updateUse(heldChanged) {
	if u := a.using; u.item != 0 && (a.held(u.hand == 1).ID != u.item || u.slot != a.heldSlot()) {
		a.release(java.CancelUse)
		a.shieldReady = max(a.shieldReady, a.clock+1)
	}
}

func (a *blockActions) shield(sneak bool) {
	a.sneaking = sneak
	if !sneak {
		if a.using.shield {
			a.release(java.ReleaseUse)
		}
		return
	}
	if a.dead || a.clock < a.shieldReady || a.dig != nil || a.using.item != 0 || a.joined.GameMode == 3 {
		return
	}
	for hand := range byte(2) {
		if s := a.held(hand == 1); items.JavaName(s.ID) == "minecraft:shield" {
			if id, ok := a.block(cellAt(vector(a.pos.Pos))); ok && world.Info(id).Name == "minecraft:scaffolding" {
				return
			}
			a.forward(a.java.UseItem(int32(hand), a.next(), a.pos.Rotation))
			a.using = activeUse{item: s.ID, hand: hand, slot: a.heldSlot(), shield: true}
			return
		}
	}
}

func finiteClick(v mgl32.Vec3) bool {
	for _, c := range v {
		if !(math.Abs(float64(c)) <= 3.2e7) {
			return false
		}
	}
	return true
}

func (a *blockActions) duplicate(key interaction, held bool) bool {
	last := a.lastUse
	if last != nil && key.hand == last.hand && key.slot == last.slot {
		// Bedrock can report a single click as both a block and an air transaction.
		same := key.face < 0 || last.face < 0 || (key.face == last.face && key.pos == last.pos)
		if same && (key.tick-last.tick < 3 || held && key.tick-last.tick < 4) {
			return true
		}
	}
	a.lastUse = &key
	return false
}

func (s *session) handView(hand byte) p.ItemStack {
	if hand == 1 {
		return s.inventory.player[45].view.Stack
	}
	return s.inventory.player[36+s.heldSlot()].view.Stack
}

func staleCrossbow(actual, reported p.ItemStack) bool {
	if actual.NBTData["chargedItem"] == nil {
		return false
	}
	loaded, _ := reported.NBTData["chargedItem"].(map[string]any)
	count, _ := loaded["Count"].(byte)
	return count == 0
}

func (a *blockActions) use(u p.UseItemTransactionData, rot model.Rotation) {
	if a.dead || a.budget == 0 || u.Hand > 1 || u.HotBarSlot < 0 || u.HotBarSlot > 8 || !finiteClick(u.Position) || !finiteClick(u.ClickedPosition) || u.TriggerType > p.TriggerTypeSimulationTick {
		return
	}
	a.budget--
	pos := javaPos(u.BlockPosition)
	if u.ActionType == p.UseItemActionBreakBlock {
		if a.joined.GameMode == 1 {
			a.action(p.PlayerActionCreativePlayerDestroyBlock, u.BlockPosition, u.BlockFace)
		} else {
			a.action(p.PlayerActionPredictDestroyBlock, u.BlockPosition, u.BlockFace)
		}
		return
	}
	key := interaction{tick: a.clock, hand: u.Hand, slot: u.HotBarSlot, face: -1}
	var state uint32
	switch u.ActionType {
	case p.UseItemActionClickBlock:
		if u.BlockFace < 0 || u.BlockFace > 5 {
			return
		}
		for _, c := range u.ClickedPosition {
			if math.Abs(float64(c)-.5) >= 1.0000001 {
				return
			}
		}
		var ok bool
		if state, ok = a.target(pos); !ok {
			return
		}
		key.pos, key.face = pos, u.BlockFace
	case p.UseItemActionClickAir, p.UseItemActionUseAsAttack:
	default:
		return
	}
	if !a.selectSlot(u.HotBarSlot) {
		return
	}
	slot := 36 + u.HotBarSlot
	if u.Hand == 1 {
		slot = 45
	}
	actual := a.inventory.player[slot]
	// A delayed click must not use a new item in the same slot.
	if staleCrossbow(actual.view.Stack, u.HeldItem.Stack) || actual.view.Stack.ItemType != u.HeldItem.Stack.ItemType || u.HeldItem.StackNetworkID != 0 && actual.view.StackNetworkID != u.HeldItem.StackNetworkID {
		a.inventory.sendSlot(&a.inventory.own, int(slot))
		if key.face >= 0 {
			a.restore(adjacent(pos, key.face))
		}
		return
	}
	// Shields are raised by sneak input. Treating a tap as use can leave one raised indefinitely.
	if key.face < 0 && items.JavaName(actual.stack.ID) == "minecraft:shield" {
		return
	}
	if a.duplicate(key, u.TriggerType == p.TriggerTypeSimulationTick) {
		return
	}
	if u.ActionType == p.UseItemActionUseAsAttack {
		if u.Hand == 0 && a.joined.GameMode != 3 && piercingWeapon(actual.stack) {
			a.forward(a.java.Dig(java.Stab, model.BlockPos{}, 0, a.next()))
			a.swing(armSwing{})
		}
		return
	}
	if key.face < 0 {
		if a.using.item != 0 && u.TriggerType == p.TriggerTypeSimulationTick {
			return
		}
		a.air(u.Hand, actual.stack, rot)
		return
	}
	frame := &frameAction{Pos: pos}
	a.dispatch(frame)
	if frame.Handled {
		return
	}
	dest := adjacent(pos, u.BlockFace)
	if actual.view.Stack.BlockRuntimeID != 0 && !a.insideBorder(dest) && (!world.Info(state).ConsumesClick || a.sneaking) {
		a.restore(dest)
		return
	}
	if _, ok := a.block(dest); !ok && dest.Y == pos.Y {
		return
	}
	v := u.ClickedPosition
	hit := java.BlockHit{Pos: pos, Face: u.BlockFace, Cursor: model.Vec3{X: float64(v[0]), Y: float64(v[1]), Z: float64(v[2])}}
	// A fast bridge click can arrive before Java confirms its supporting block.
	if state == 0 && a.predictions[pos] != 0 && a.bridge == nil && actual.view.Stack.BlockRuntimeID != 0 && u.BlockFace >= 2 {
		a.bridge = &bridgePlacement{key, hit, actual.stack.ID, u.BlockRuntimeID}
		return
	}
	if state == 0 || u.BlockRuntimeID != 0 && u.BlockRuntimeID != world.NetworkID(state) {
		a.restore(pos)
		a.restore(dest)
		return
	}
	info := world.Info(state)
	name := items.JavaName(actual.stack.ID)
	eye := a.eye()
	hit.Inside = inReach(eye, pos, 1e-6)
	a.endDig(false)
	a.inventory.lastBlock = u.BlockPosition
	if rayUse(name, info, a.sneaking) {
		a.air(u.Hand, actual.stack, aim(eye, hit))
		if strings.HasSuffix(name, "bucket") {
			a.rememberSound(hit, state, int32(u.Hand))
		}
		if u.ClientPrediction == p.ClientPredictionSuccess {
			switch {
			case name == "minecraft:bucket":
				a.predict(pos)
			case strings.HasSuffix(name, "_bucket") && name != "minecraft:milk_bucket", name == "minecraft:lily_pad", name == "minecraft:frogspawn":
				a.predict(dest)
			}
		}
		return
	}
	a.useOn(int32(u.Hand), hit, state)
	if u.ClientPrediction == p.ClientPredictionSuccess {
		if info.ConsumesClick && !a.sneaking || actual.view.Stack.BlockRuntimeID == 0 || info.Name == "minecraft:water" {
			a.predict(pos)
		} else {
			a.predict(dest)
		}
	}
}

func rayUse(name string, block world.BlockInfo, sneaking bool) bool {
	if !sneaking && (block.ConsumesClick || strings.HasSuffix(block.Name, "cauldron")) {
		return false
	}
	switch name {
	case "minecraft:powder_snow_bucket", "minecraft:carrot", "minecraft:potato", "minecraft:glow_berries", "minecraft:sweet_berries":
		return false
	case "minecraft:bucket", "minecraft:glass_bottle", "minecraft:lily_pad", "minecraft:frogspawn", "minecraft:fishing_rod", "minecraft:ender_pearl", "minecraft:splash_potion", "minecraft:lingering_potion":
		return true
	}
	if continuous(name) {
		return true
	}
	return strings.HasSuffix(name, "_boat") || strings.HasSuffix(name, "_raft") || strings.HasSuffix(name, "_bucket") || (block.Name == "minecraft:water" && strings.HasSuffix(name, "_spawn_egg"))
}

func aim(eye model.Vec3, h java.BlockHit) model.Rotation {
	x, y, z := float64(h.Pos.X)+h.Cursor.X-eye.X, float64(h.Pos.Y)+h.Cursor.Y-eye.Y, float64(h.Pos.Z)+h.Cursor.Z-eye.Z
	return model.Rotation{Yaw: float32(math.Atan2(-x, z) * 180 / math.Pi), Pitch: float32(-math.Atan2(y, math.Hypot(x, z)) * 180 / math.Pi)}
}

func (a *blockActions) air(hand byte, stack items.Stack, rot model.Rotation) {
	if stack.Count == 0 || a.joined.GameMode == 3 {
		return
	}
	a.endDig(false)
	a.forward(a.java.UseItem(int32(hand), a.next(), rot))
	name := items.JavaName(stack.ID)
	if name == "minecraft:goat_horn" {
		a.horn(hand)
	}
	if name == "minecraft:crossbow" && a.handView(hand).NBTData["chargedItem"] != nil {
		a.using = activeUse{}
		return
	}
	if continuous(name) {
		a.using = activeUse{item: stack.ID, hand: hand, slot: a.heldSlot()}
	}
}

func continuous(name string) bool {
	switch name {
	case "minecraft:bow", "minecraft:crossbow", "minecraft:trident", "minecraft:spyglass", "minecraft:goat_horn", "minecraft:brush", "minecraft:potion", "minecraft:milk_bucket":
		return true
	}
	v, _ := dragonfly.ItemByName(name, 0)
	_, ok := v.(item.Consumable)
	return ok
}

func (a *blockActions) startUsing(rot model.Rotation) {
	if a.using.item != 0 || a.budget == 0 {
		return
	}
	stack := a.held(false)
	if a.handView(0).NBTData["chargedItem"] != nil || !continuous(items.JavaName(stack.ID)) || a.duplicate(interaction{tick: a.clock, face: -1, slot: a.heldSlot()}, false) {
		return
	}
	a.budget--
	a.air(0, stack, rot)
}

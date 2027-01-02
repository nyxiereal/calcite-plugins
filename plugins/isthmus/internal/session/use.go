package session

import (
	"math"
	"slices"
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
	tick   uint64
	pos    model.BlockPos
	face   int32
	hand   byte
	slot   int32
	placed bool // the client already shows the block and took its item
}
type activeUse struct {
	item           int32
	hand           byte
	slot           int32
	shield         bool
	started        bool
	startClock     uint64
	pendingRelease bool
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
	// A quick bow shot or food tap arriving in one burst would cancel on Java if released on the start tick.
	if action == java.ReleaseUse && a.using.started && !a.using.shield && a.using.startClock == a.clock {
		a.using.pendingRelease = true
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

func (a *blockActions) inputTick() uint64 {
	if a.clientTick != 0 {
		return a.clientTick
	}
	return a.clock
}

func (a *blockActions) duplicate(key interaction, held bool) bool {
	last := a.lastUse
	if last != nil && key.hand == last.hand && key.slot == last.slot && key.tick >= last.tick {
		// Bedrock can report a single click as both a block and an air transaction.
		same := key.face < 0 || last.face < 0 || (key.face == last.face && key.pos == last.pos)
		// Holding the button repeats a click that can't work yet, such as one below a jumping player. The one that
		// places the block is new, however soon it follows.
		same = same && (last.placed || !key.placed)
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

// refuse takes back what the client predicted for a click that Java never hears about.
func (a *blockActions) refuse(u *p.UseItemTransactionData) {
	if u.ActionType == p.UseItemActionClickBlock && u.BlockFace >= 0 && u.BlockFace <= 5 {
		pos := javaPos(u.BlockPosition)
		for _, at := range [2]model.BlockPos{pos, adjacent(pos, u.BlockFace)} {
			if inReach(a.eye(), at, 16) {
				a.restore(at)
			}
		}
	}
	if u.ClientPrediction == p.ClientPredictionSuccess && u.Hand <= 1 && u.HotBarSlot >= 0 && u.HotBarSlot <= 8 {
		a.inventory.sendSlot(&a.inventory.own, useSlot(u.Hand, u.HotBarSlot))
	}
}

func useSlot(hand byte, slot int32) int {
	if hand == 1 {
		return 45
	}
	return int(36 + slot)
}

// spentItem is an item the client took for a click. Java says nothing about the item if it refuses the click.
type spentItem struct {
	slot    int
	id, seq int32
	due     uint64
}

// Java can send the changed stack a tick after the acknowledgement.
const spentGrace = 2

func (a *blockActions) spend(hand byte, slot int32) {
	n := useSlot(hand, slot)
	if len(a.spent) < 64 {
		a.spent = append(a.spent, spentItem{slot: n, id: a.inventory.player[n].view.StackNetworkID, seq: a.seq})
	}
}

// returnSpent gives items back for clicks that Java acknowledged without taking anything.
func (a *blockActions) returnSpent() {
	for len(a.spent) > 0 {
		e := a.spent[0]
		if e.due == 0 || a.clock < e.due {
			return
		}
		a.spent = a.spent[1:]
		if a.inventory.player[e.slot].view.StackNetworkID == e.id && !slices.ContainsFunc(a.spent, func(next spentItem) bool { return next.slot == e.slot }) {
			a.inventory.sendSlot(&a.inventory.own, e.slot)
		}
	}
}

func (a *blockActions) use(u p.UseItemTransactionData, rot model.Rotation) {
	if a.dead || u.Hand > 1 || u.HotBarSlot < 0 || u.HotBarSlot > 8 || !finiteClick(u.Position) || !finiteClick(u.ClickedPosition) || u.TriggerType > p.TriggerTypeSimulationTick {
		return
	}
	if u.ActionType == p.UseItemActionBreakBlock {
		if a.joined.GameMode == 1 {
			a.action(p.PlayerActionCreativePlayerDestroyBlock, u.BlockPosition, u.BlockFace)
		} else {
			a.action(p.PlayerActionPredictDestroyBlock, u.BlockPosition, u.BlockFace)
		}
		return
	}
	pos := javaPos(u.BlockPosition)
	if a.budget == 0 {
		a.refuse(&u)
		return
	}
	a.budget--
	key := interaction{tick: a.inputTick(), hand: u.Hand, slot: u.HotBarSlot, face: -1}
	var state uint32
	switch u.ActionType {
	case p.UseItemActionClickBlock:
		if u.BlockFace < 0 || u.BlockFace > 5 {
			return
		}
		for _, c := range u.ClickedPosition {
			if math.Abs(float64(c)-.5) >= 1.0000001 {
				a.refuse(&u)
				return
			}
		}
		var ok bool
		if state, ok = a.target(pos); !ok {
			a.refuse(&u)
			return
		}
		key.pos, key.face = pos, u.BlockFace
	case p.UseItemActionClickAir, p.UseItemActionUseAsAttack:
	default:
		return
	}
	if !a.selectSlot(u.HotBarSlot) {
		a.refuse(&u)
		return
	}
	slot := useSlot(u.Hand, u.HotBarSlot)
	actual := a.inventory.player[slot]
	info := world.Info(state)
	key.placed = key.face >= 0 && u.ClientPrediction == p.ClientPredictionSuccess && actual.view.Stack.BlockRuntimeID != 0 && (!info.ConsumesClick || a.sneaking)
	// A delayed click must not use a new item in the same slot, or reopen a window.
	if a.inventory.settling() || staleCrossbow(actual.view.Stack, u.HeldItem.Stack) || !actual.matchesHeld(u.HeldItem) {
		a.inventory.sendSlot(&a.inventory.own, slot)
		a.refuse(&u)
		return
	}
	// Shields are raised by sneak input. Treating a tap as use can leave one raised indefinitely.
	if key.face < 0 && items.JavaName(actual.stack.ID) == "minecraft:shield" {
		return
	}
	if a.duplicate(key, u.TriggerType == p.TriggerTypeSimulationTick) {
		if key.placed {
			a.spend(u.Hand, u.HotBarSlot)
		}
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
	if actual.view.Stack.BlockRuntimeID != 0 && !a.insideBorder(dest) && (!info.ConsumesClick || a.sneaking) {
		a.refuse(&u)
		return
	}
	if _, ok := a.block(dest); !ok && dest.Y == pos.Y {
		a.refuse(&u)
		return
	}
	v := u.ClickedPosition
	hit := java.BlockHit{Pos: pos, Face: u.BlockFace, Cursor: model.Vec3{X: float64(v[0]), Y: float64(v[1]), Z: float64(v[2])}}
	// A fast click on a new block can arrive before Java confirms that block.
	if state == 0 && (a.predictions[pos] != 0 || a.bridgePending(pos)) && len(a.bridges) < maxBridges && actual.view.Stack.BlockRuntimeID != 0 {
		if !key.placed {
			return
		}
		if len(a.bridges) == 0 {
			a.bridgeSince = a.clock
		}
		a.bridges = append(a.bridges, bridgePlacement{key, u, hit, actual.stack.ID})
		return
	}
	// The client may draw the clicked block a little differently, such as grass that Java has since turned to dirt.
	// Refuse a click that could open something the client doesn't see, and one into a block the client has lost.
	if state == 0 || u.BlockRuntimeID == world.NetworkID(0) || u.BlockRuntimeID != 0 && u.BlockRuntimeID != world.NetworkID(state) && info.ConsumesClick && !a.sneaking {
		a.refuse(&u)
		return
	}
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
			a.spend(u.Hand, u.HotBarSlot)
			if name != "minecraft:milk_bucket" {
				a.predict(pos)
				a.predict(dest)
			}
		}
		return
	}
	if key.face >= 0 && u.ClientPrediction == p.ClientPredictionFailure && u.TriggerType == p.TriggerTypeSimulationTick && actual.view.Stack.BlockRuntimeID != 0 && (!info.ConsumesClick || a.sneaking) {
		// Java would answer that the spot is empty. By then the client may have placed the block, and would remove it.
		return
	}
	a.useOn(int32(u.Hand), hit, state)
	if u.ClientPrediction == p.ClientPredictionSuccess {
		a.spend(u.Hand, u.HotBarSlot)
		if key.placed && info.Name != "minecraft:water" {
			a.predict(dest)
		} else {
			// Seeds, tools and buckets can change either block.
			a.predict(pos)
			a.predict(dest)
		}
	}
}

// rayUse says whether Java ignores a click on this block and uses the item in the air instead.
func rayUse(name string, block world.BlockInfo, sneaking bool) bool {
	if !sneaking && (block.ConsumesClick || strings.HasSuffix(block.Name, "cauldron")) {
		return false
	}
	switch name {
	case "minecraft:powder_snow_bucket", "minecraft:carrot", "minecraft:potato", "minecraft:glow_berries", "minecraft:sweet_berries":
		return false
	case "minecraft:bucket", "minecraft:glass_bottle", "minecraft:lily_pad", "minecraft:frogspawn", "minecraft:fishing_rod", "minecraft:ender_pearl", "minecraft:splash_potion", "minecraft:lingering_potion",
		"minecraft:snowball", "minecraft:egg", "minecraft:blue_egg", "minecraft:brown_egg", "minecraft:wind_charge", "minecraft:experience_bottle",
		"minecraft:writable_book", "minecraft:written_book", "minecraft:knowledge_book", "minecraft:map", "minecraft:elytra":
		return true
	case "minecraft:ender_eye":
		return block.Name != "minecraft:end_portal_frame"
	}
	for _, worn := range []string{"_helmet", "_chestplate", "_leggings", "_boots", "bundle"} {
		if strings.HasSuffix(name, worn) {
			return true
		}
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
		a.using = activeUse{item: stack.ID, hand: hand, slot: a.heldSlot(), started: true, startClock: a.clock}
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
	if a.using.item != 0 || a.budget == 0 || a.inventory.settling() {
		return
	}
	stack := a.held(false)
	if a.handView(0).NBTData["chargedItem"] != nil || !continuous(items.JavaName(stack.ID)) || a.duplicate(interaction{tick: a.inputTick(), face: -1, slot: a.heldSlot()}, false) {
		return
	}
	a.budget--
	a.air(0, stack, rot)
}

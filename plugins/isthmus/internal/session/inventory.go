package session

import (
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type heldChanged struct{}

// clickBudget covers two whole stacks crafted from split ingredients. It fills up again in 16 ticks.
const clickBudget = 2 * maxClicks

type inventorySlot struct {
	stack    items.Stack
	view     p.ItemInstance
	request  int32
	previous [4]int32
	recent   [4]int32 // prior IDs of the same stack after server consumption or durability wear
	cooked   [4]int32 // prior IDs of the same stack after Java changed its count either way
	contents *packet.InventoryContent
	lost     *lostItem
}

// lostItem is what a slot held before Java changed it. Java takes items out of a slot for a moment while it works
// through a recipe. The client's next request still names the request that put them there.
type lostItem struct {
	stack       items.Stack
	id, request int32
	at          time.Time
}

type inventory struct {
	*session
	ctx          items.Context
	player       [46]inventorySlot
	cursor       inventorySlot
	selected     int32
	nextID       int32
	own          inventoryMenu
	menu         *inventoryMenu
	closedID     int32
	closedLayout items.Layout
	nextWindow   byte
	takeBook     bool
	closing      *packet.ContainerClose
	deferred     []p.ItemStackRequest // sent while a recipe was still waiting for Java
	changed      time.Time            // when a window last opened or closed
	refreshAt    time.Time            // when Java last sent a whole window that the client hasn't got yet
	refreshTicks int
	latency      int64
	lastBlock    p.BlockPos
	lastEntity   int64
	creative     map[uint32]bool
	budget       int
	mounts       map[int32]int
	recipes      items.RecipeBook
	available    items.Recipes
	products     map[uint32]craftRecipe
	recipeDirty  bool
	recipeReload bool
	recipeIDs    map[uint32]string
	grids        map[p.ItemType][]gridRecipe
	learned      uint32
}

func init() {
	register(func(s *session) {
		i := &inventory{session: s}
		s.inventory = i
		i.own = i.makeMenu(items.Player(), 0)
		i.menu = &i.own
		i.listen()
		i.containers()
		i.crafting()
		i.budget = clickBudget
		on(s, func(tick) { i.budget = min(i.budget+clickBudget/16, clickBudget) })
		on(s, func(tick) { i.refresh() })
		on(s, func(pk *packet.ItemStackRequest) { i.requests(pk.Requests) })
		on(s, func(pk *packet.PlayerAuthInput) {
			if r, ok := pk.ItemStackRequest.Value(); ok {
				i.requests([]p.ItemStackRequest{r})
			}
		})
		on(s, i.legacy)
		i.ctx.Render = s.language.Plain
		i.ctx.SequentialBlocks = !world.UseBlockNetworkIDHashes
		on(s, func(e java.Joined) {
			names := e.Registries.Names
			i.ctx.Enchantments = names["minecraft:enchantment"]
			i.ctx.Instruments = names["minecraft:instrument"]
			i.ctx.BannerPatterns = names["minecraft:banner_pattern"]
			i.ctx.TrimPatterns = names["minecraft:trim_pattern"]
			i.ctx.TrimMaterials = names["minecraft:trim_material"]
			i.tags(e.Registries.Tags)
		})
		on(s, func(e java.Tags) {
			i.joined.Registries.Tags = e.Tags
			i.tags(e.Tags)
			i.recipeDirty, i.recipeReload = true, true
		})
		on(s, func(worldStarted) {
			if i.creative == nil {
				data := i.ctx.CreativeContent()
				i.creative = make(map[uint32]bool, len(data.Items))
				for _, entry := range data.Items {
					i.creative[entry.CreativeItemNetworkID] = true
				}
				s.send(data)
			}
		})
		on(s, func(spawned) {
			if i.recipeIDs == nil {
				i.recipeDirty = true
				i.send(i.recipePackets()...)
			}
			i.sync()
		})
		on(s, func(e java.HeldSlot) {
			if e.Slot >= 0 && e.Slot < 9 {
				i.selected = e.Slot
				s.resendHeld()
				s.dispatch(heldChanged{})
			}
		})
		on(s, func(e *packet.MobEquipment) {
			if e.EntityRuntimeID == self && e.WindowID == p.WindowIDInventory {
				s.selectSlot(int32(e.HotBarSlot))
			}
		})
	})
}

func (i *inventory) tags(tags map[string]map[string][]int32) {
	i.ctx.ItemTags = tags["minecraft:item"]
	i.ctx.BlockTags = tags["minecraft:block"]
}
func (s *session) itemContext() *items.Context { return &s.inventory.ctx }
func (s *session) heldSlot() int32             { return s.inventory.selected }
func (s *session) held(offhand bool) items.Stack {
	if offhand {
		return s.inventory.player[45].stack
	}
	return s.inventory.player[36+s.heldSlot()].stack
}
func (s *session) helmet() items.Stack { return s.inventory.player[5].stack }
func (s *session) resendHeld() {
	n := s.heldSlot()
	s.send(&packet.PlayerHotBar{SelectedHotBarSlot: uint32(n), SelectHotBarSlot: true}, &packet.MobEquipment{EntityRuntimeID: self, NewItem: s.inventory.player[36+n].view, InventorySlot: byte(n), HotBarSlot: byte(n)})
}
func (s *session) selectSlot(n int32) bool {
	if n < 0 || n > 8 {
		s.resendHeld()
		return false
	}
	if n != s.heldSlot() {
		if err := s.java.HeldSlot(int16(n)); err != nil {
			s.forward(err)
			return false
		}
		s.inventory.selected = n
		s.dispatch(heldChanged{})
	}
	return true
}

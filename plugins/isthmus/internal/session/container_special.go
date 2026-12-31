package session

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (i *inventory) specialMenus() {
	i.mounts = make(map[int32]int)
	on(i.session, func(e java.EntitySpawn) {
		t, ok := entity.Lookup(e.Type)
		if !ok || len(i.mounts) >= entity.MaxTracked {
			return
		}
		switch t.Java {
		case "minecraft:donkey", "minecraft:mule", "minecraft:camel", "minecraft:skeleton_horse":
			i.mounts[e.EntityID] = 0
		case "minecraft:llama", "minecraft:trader_llama":
			i.mounts[e.EntityID] = 1
		}
	})
	on(i.session, func(e java.EntityRemove) { delete(i.mounts, e.EntityID) })
	on(i.session, func(worldReset) { clear(i.mounts) })
	on(i.session, i.offers)
}

func (i *inventory) mountEquip() {
	m := i.menu
	var slots []map[string]any
	for n := range 2 {
		if _, ok := m.layout.Bedrock(n); !ok {
			continue
		}
		names := []string{"saddle"}
		if n == 1 {
			if _, ok := m.layout.Bedrock(0); !ok {
				names = []string{"carpet"}
			} else {
				names = []string{"leather_horse_armor", "copper_horse_armor", "iron_horse_armor", "golden_horse_armor", "diamond_horse_armor", "netherite_horse_armor"}
			}
		}
		var accepted []map[string]any
		for _, name := range names {
			accepted = append(accepted, map[string]any{"slotItem": map[string]any{"Aux": int16(32767), "Name": "minecraft:" + name}})
		}
		slots = append(slots, map[string]any{"acceptedItems": accepted, "item": accepted[0]["slotItem"], "slotNumber": int32(n)})
	}
	raw, err := nbt.Marshal(map[string]any{"slots": slots})
	if err != nil {
		i.err = err
		return
	}
	i.send(&packet.UpdateEquip{WindowID: m.window, WindowType: p.ContainerTypeHorse, EntityUniqueID: m.entity, Size: int32(m.layout.Len() - 36), SerialisedInventoryData: raw})
}

var itemNames = func() map[int32]string {
	out := map[int32]string{}
	for _, entry := range items.Registry() {
		out[int32(entry.RuntimeID)] = entry.Name
	}
	return out
}()

func (i *inventory) tradeTag(s items.Stack) map[string]any {
	if s.Count == 0 {
		return map[string]any{}
	}
	item, err := i.ctx.Bedrock(s, 1)
	if err != nil {
		item, _ = i.ctx.Bedrock(items.Stack{ID: s.ID, Count: s.Count}, 1)
	}
	v := item.Stack
	tag := map[string]any{"Count": byte(v.Count), "Damage": int16(v.MetadataValue), "Name": itemNames[v.NetworkID]}
	if len(v.NBTData) > 0 {
		tag["tag"] = v.NBTData
	}
	return tag
}

func (i *inventory) offers(e java.MerchantOffers) {
	m := i.menu
	if m.id != e.ContainerID || m.layout.ContainerType != p.ContainerTypeTrade {
		return
	}
	if !m.opened {
		m.offers = &e
		return
	}
	m.trades = slices.Clone(e.Offers)
	tier := max(0, min(4, e.Level-1))
	rows := make([]map[string]any, 0, len(e.Offers))
	for n, offer := range e.Offers {
		buy := offer.Buy
		extra := math.Max(0, math.Floor(float64(buy.Count)*float64(offer.Demand)*float64(offer.Multiplier)))
		buy.Count = int32(math.Max(1, math.Min(float64(buy.MaxCount()), float64(buy.Count)+extra+float64(offer.SpecialPrice))))
		uses, limit := max(0, offer.Uses), max(0, offer.MaxUses)
		if offer.Exhausted {
			uses = limit
		}
		rows = append(rows, map[string]any{
			"netId": int32(n + 1), "tier": tier, "uses": uses, "maxUses": limit, "rewardExp": byte(1), "traderExp": offer.XP,
			"buyA": i.tradeTag(buy), "buyB": i.tradeTag(offer.Second), "sell": i.tradeTag(offer.Sell),
			"buyCountA": offer.Buy.Count, "buyCountB": offer.Second.Count, "demand": offer.Demand, "priceMultiplierA": offer.Multiplier, "priceMultiplierB": float32(0),
		})
	}
	var xp []map[string]int32
	for n, v := range []int32{0, 10, 70, 150, 250} {
		xp = append(xp, map[string]int32{strconv.Itoa(n): v})
	}
	raw, err := nbt.Marshal(map[string]any{"Recipes": rows, "TierExpRequirements": xp})
	if err != nil {
		i.err = err
		return
	}
	i.send(&packet.UpdateTrade{WindowID: m.window, WindowType: p.ContainerTypeTrade, TradeTier: tier, VillagerUniqueID: m.entity, EntityUniqueID: self, DisplayName: m.title, NewTradeUI: true, DemandBasedPrices: true, SerialisedOffers: raw})
}

const enchantBase = uint32(1 << 29)

func (i *inventory) enchantOptions() {
	data := i.menu.data
	options := make([]p.EnchantmentOption, 3)
	for n := range 3 {
		opt := &options[n]
		if data[n] <= 0 || data[n+7] <= 0 {
			continue
		}
		id, ok := i.ctx.EnchantmentID(int32(data[n+4]))
		if !ok {
			continue
		}
		opt.Cost = byte(min(255, data[n]))
		opt.RecipeNetworkID = enchantBase + uint32(n)
		opt.Name = strings.TrimPrefix(i.ctx.Enchantments[data[n+4]], "minecraft:")
		opt.Enchantments.Enchantments[0] = []p.EnchantmentInstance{{Type: id, Level: byte(min(255, data[n+7]))}}
	}
	i.send(&packet.PlayerEnchantOptions{Options: options})
}

package session

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

func TestBlockedEntityInteractions(t *testing.T) {
	for _, reason := range []string{"sleeping", "inventory", "container"} {
		t.Run(reason, func(t *testing.T) {
			a, sent := recordingActors(t)
			a.java = &java.Client{}
			a.installCombat()
			a.inventory.session = a.session
			a.inventory.own = a.inventory.makeMenu(items.Player(), 0)
			a.inventory.menu = &a.inventory.own
			a.attacks = rate.NewLimiter(0, 1)
			a.uses = rate.NewLimiter(0, 1)
			a.add(42, uuid.New(), 68, 0, java.Position{}, 0, false)
			a.flush()
			*sent = nil
			switch reason {
			case "sleeping":
				if err := a.local.state.Apply([]byte{14, byte(entity.OPTIONAL_BLOCK_POS), 1, 0, 0, 0, 0, 0, 0, 0, 0, 255}); err != nil {
					t.Fatal(err)
				}
			case "inventory":
				a.inventory.own.opened = true
			case "container":
				a.inventory.menu = &inventoryMenu{id: 1, opened: true}
			}
			click := func() {
				for _, action := range []int32{p.UseItemOnEntityActionAttack, p.UseItemOnEntityActionInteract} {
					a.dispatch(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{ActionType: action, TargetEntityRuntimeID: 44}})
				}
			}
			click()
			// A frame action reaches interact without passing through InventoryTransaction.
			a.interact(44, true, 0, [3]float32{})
			a.interact(44, false, 0, [3]float32{})
			a.dispatch(&packet.InventoryTransaction{TransactionData: &p.UseItemOnEntityTransactionData{TargetEntityRuntimeID: 44, HeldItem: p.ItemInstance{StackNetworkID: 33}}})
			a.dispatch(&packet.Animate{EntityRuntimeID: self, ActionType: packet.AnimateActionSwingArm})
			if text, _ := a.prompt(a.all[42]); text != "" {
				t.Fatal("blocked prompt", text)
			}
			if a.attacks.Tokens() != 1 || a.uses.Tokens() != 1 || len(*sent) != 0 {
				t.Fatal("blocked click reached combat or inventory", a.attacks.Tokens(), a.uses.Tokens(), *sent)
			}
			a.inventory.menu.opened = false
			if err := a.local.state.Apply([]byte{14, byte(entity.OPTIONAL_BLOCK_POS), 0, 255}); err != nil {
				t.Fatal(err)
			}
			click()
			if a.attacks.Tokens() != 0 || a.uses.Tokens() != 0 {
				t.Fatal("valid clicks blocked after closing or waking")
			}
		})
	}
}

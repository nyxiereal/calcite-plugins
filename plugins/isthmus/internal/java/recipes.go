package java

import "github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"

type BookTab struct{ Open, Filtering bool }
type RecipeSettings struct{ Crafting, Furnace, BlastFurnace, Smoker BookTab }
type RecipeOperation byte

const (
	RecipeProperties RecipeOperation = iota // Property sets and stonecutter recipes.
	RecipeAdd
	RecipeRemove
)

// RecipeUpdate owns the checked packet body. Apply it in order to a session's recipe book.
type RecipeUpdate struct {
	Operation RecipeOperation
	Data      []byte
}

func (e RecipeUpdate) Apply(book *items.RecipeBook) error {
	switch e.Operation {
	case RecipeProperties:
		return book.Update(e.Data)
	case RecipeAdd:
		return book.Add(e.Data)
	case RecipeRemove:
		return book.Remove(e.Data)
	}
	return errInvalid
}

type GhostRecipe struct {
	ContainerID int32
	Display     []byte
}

func init() {
	play.register((*session).recipes, 76, 77, 137)
	play.register((*session).recipeSettings, 78)
	play.register((*session).ghost, 65)
}

func (s *session) recipes(r *reader) error {
	op := RecipeProperties
	if r.id == 76 {
		op = RecipeAdd
	} else if r.id == 77 {
		op = RecipeRemove
	}
	e := RecipeUpdate{op, append([]byte(nil), r.b...)}
	if err := e.Apply(&items.RecipeBook{}); err != nil {
		return err
	}
	return s.emit(e)
}

func (s *session) recipeSettings(r *reader) error {
	tab := func() BookTab { return BookTab{r.bool(), r.bool()} }
	return s.publish(r, RecipeSettings{tab(), tab(), tab(), tab()})
}

func (s *session) ghost(r *reader) error {
	id := r.varint()
	if r.err != nil || len(r.b) > 2<<20 {
		return errInvalid
	}
	// A ghost is one display with no ID, group, category, ingredients or book flags.
	entry := append(packet{1, 0}, r.b...)
	if err := new(items.RecipeBook).Add(append(entry, 0, 0, 0, 0, 1)); err != nil {
		return err
	}
	return s.emit(GhostRecipe{id, append([]byte(nil), r.b...)})
}

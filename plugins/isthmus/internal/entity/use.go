package entity

func (s *State) UseHand() (Slot, bool) {
	flags := s.integer("LIVING_ENTITY_FLAGS")
	return Slot((flags >> 1) & 1), flags&1 != 0
}

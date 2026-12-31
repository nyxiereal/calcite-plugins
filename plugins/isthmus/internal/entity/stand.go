package entity

// StandHead returns the head pose and model scale for an armour stand.
func (s *State) StandHead() (pitch, yaw, scale float32) {
	pose, _ := s.data["HEAD_POSE"].([3]float32)
	scale = s.Scale
	if s.integer("CLIENT_FLAGS")&1 != 0 {
		scale *= .5
	}
	return pose[0], pose[1], scale
}

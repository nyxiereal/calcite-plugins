package entity

// Command registries use the same Java identifiers as entity updates.
func CommandResources(registry string) []string {
	switch registry {
	case "minecraft:mob_effect":
		return mobeffectNames[:]
	case "minecraft:attribute":
		return attributeNames[:]
	}
	return nil
}

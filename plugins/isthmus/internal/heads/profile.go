// Package heads draws player heads using skins without changing the block palette.
package heads

// Textures reads the signed or unsigned Java profile property used by the skin cache.
func Textures(profile map[string]any) string {
	properties, _ := profile["properties"].([]any)
	for _, property := range properties {
		p, _ := property.(map[string]any)
		name, _ := p["name"].(string)
		if name == "textures" {
			value, _ := p["value"].(string)
			if len(value) <= 16<<10 {
				return value
			}
		}
	}
	return ""
}

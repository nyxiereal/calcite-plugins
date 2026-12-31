package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
)

// The Geyser artifact stays outside the tree. Generation runs this cross-check
// against the full default patches, including nested templates and holders.
func TestVanillaDefaults(t *testing.T) {
	path := os.Getenv("ITEM_DEFAULTS")
	if path == "" {
		t.Skip("run tools/items/generate.sh to check the pinned inputs")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var defaults []struct {
		Key        string
		Components map[string][]byte
	}
	if err = json.NewDecoder(f).Decode(&defaults); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, d := range defaults {
		for key, data := range d.Components {
			if len(data) == 0 || items.ComponentName(int32(data[0])) != key {
				t.Fatal(d.Key, key)
			}
			packet := append([]byte{1, 1, 1, 0}, data...)
			s, n, err := items.Decode(packet)
			if err != nil || n != len(packet) {
				t.Fatalf("%s %s decoded %d/%d: %v", d.Key, key, n, len(packet), err)
			}
			got, err := items.Encode(s)
			if err != nil || !bytes.Equal(got, packet) {
				t.Fatal(d.Key, key, err)
			}
			count++
		}
	}
	if len(defaults) != 1686 || count < 20000 {
		t.Fatal("incomplete defaults")
	}
	t.Logf("%d default component values", count)
}

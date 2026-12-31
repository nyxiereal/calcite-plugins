package items

import (
	"bytes"
	"encoding/hex"
	"testing"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Minimal protocol 779 fixtures. Append a second component to catch both
// short reads and reads past the value into the next component ID.
func fixture(id int32) []byte {
	var s string
	switch id {
	case 0, 22, 45, 50, 60, 62, 82, 83:
		s = "0a00"
	case 4, 20, 34, 121:
		s = ""
	case 5:
		s = "00013e4ccccd"
	case 6, 9:
		s = "08000178"
	case 7, 48, 55:
		s = "00000001"
	case 10, 35, 74:
		s = "0178"
	case 17:
		s = "00000000"
	case 18:
		s = "010000"
	case 23:
		s = "013f80000000"
	case 24:
		s = "3f80000001000100"
	case 25, 81:
		s = "01010000"
	case 26, 29:
		s = "0000000000"
	case 27, 33, 68:
		s = "0201"
	case 28:
		s = "003f8000000101"
	case 30:
		s = "000000000000000000000000000000000000000000000000"
	case 32:
		s = "0000000000010101000000"
	case 37:
		s = "000000000000000000000000000000000000000000000000"
	case 38:
		s = "01000000"
	case 39:
		s = "0a00000000000000003f8000000000"
	case 40, 41:
		s = "0106"
	case 52, 53:
		s = "0101010000"
	case 54:
		s = "0103000000"
	case 57:
		s = "01017800"
	case 58:
		s = "017800017900010800017a0001"
	case 59:
		s = "0101"
	case 61, 63:
		s = "010a00"
	case 64, 65, 67, 84, 110:
		s = "01"
	case 69:
		s = "090000000000"
	case 70:
		s = "0001"
	case 71:
		s = "0000000000"
	case 72:
		s = "0100"
	case 73:
		s = "00010178000000000000"
	case 75:
		s = "010102"
	case 77:
		s = "00000000"
	case 78:
		s = "010101010000"
	case 85:
		s = "0100000001"
	case 86, 87:
		s = "0100000001013f800000"
	case 88:
		s = "02013f800000"
	case 119, 120:
		s = "080000080000080000080000000f00"
	default:
		s = "00"
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
func TestEveryComponent(t *testing.T) {
	for i, name := range table.Components {
		t.Run(short(name), func(t *testing.T) {
			value := fixture(int32(i))
			wire := append([]byte{1, 1, 2, 0, byte(i)}, value...)
			sentinel := byte(4)
			if i == 4 {
				sentinel = 34
			}
			wire = append(wire, sentinel)
			stack, n, err := Decode(wire)
			if err != nil || n != len(wire) || len(stack.Added) != 2 || !bytes.Equal(stack.Added[0].Data, value) {
				t.Fatalf("decoded %d of %x: %v", n, wire, err)
			}
			out, err := Encode(stack)
			if err != nil || !bytes.Equal(wire, out) {
				t.Fatal(out, err)
			}
			delimited, err := EncodeDelimited(stack)
			if err != nil {
				t.Fatal(err)
			}
			back, n, err := DecodeDelimited(delimited)
			if err != nil || n != len(delimited) || len(back.Added) != 2 || !bytes.Equal(back.Added[0].Data, value) {
				t.Fatal(back, n, err)
			}
			instance, err := (Context{}).Bedrock(stack, 1)
			if err != nil {
				t.Fatal(err)
			}
			var data bytes.Buffer
			p.NewWriter(&data, 0).ItemInstance(&instance)
			var got p.ItemInstance
			p.NewReader(&data, 0, true).ItemInstance(&got)
			if data.Len() != 0 || got.StackNetworkID != 1 {
				t.Fatal(got)
			}
		})
	}
}
func TestRegistryPackets(t *testing.T) {
	var buf bytes.Buffer
	reg := packet.ItemRegistry{Items: Registry()}
	reg.Marshal(p.NewWriter(&buf, 0))
	var got packet.ItemRegistry
	got.Marshal(p.NewReader(&buf, 0, false))
	if len(got.Items) != len(reg.Items) || buf.Len() != 0 {
		t.Fatal(len(got.Items))
	}
	creative := (Context{}).CreativeContent()
	creative.Marshal(p.NewWriter(&buf, 0))
	var decoded packet.CreativeContent
	decoded.Marshal(p.NewReader(&buf, 0, false))
	if len(decoded.Items) != 1870 || len(decoded.Groups) != 122 || buf.Len() != 0 {
		t.Fatal(len(decoded.Items), len(decoded.Groups))
	}
	checkCreativeGroups(t, Context{}, &decoded)
}

func checkCreativeGroups(t *testing.T, c Context, catalogue *packet.CreativeContent) {
	t.Helper()
	used := make([]bool, len(catalogue.Groups))
	var previous uint32
	for _, item := range catalogue.Items {
		id := item.CreativeItemNetworkID
		if _, ok := c.CreativePreset(id); !ok || id <= previous || item.GroupIndex >= uint32(len(used)) {
			t.Fatalf("invalid preset %d or group %d", id, item.GroupIndex)
		}
		previous = id
		used[item.GroupIndex] = true
		g := catalogue.Groups[item.GroupIndex]
		want := table.Groups[table.Creative[id-1].Group]
		if g.Name != want.Name || g.Category != want.Category || g.Name != "" && g.Icon.Count == 0 {
			t.Fatalf("wrong creative group for preset %d", id)
		}
	}
	for i, ok := range used {
		if !ok {
			t.Fatalf("empty creative group %d", i)
		}
	}
}

func TestFormatting(t *testing.T) {
	c := Context{Translations: map[string]string{"key": "%2$s %% %1$s"}}
	v := map[string]any{"translate": "key", "with": []any{"A", "B"}, "color": "#ff5555", "extra": []any{map[string]any{"text": "!", "bold": true}}}
	if got := c.Text(v); got != "§cB % A§r§c§l!" {
		t.Fatal(got)
	}
	v["extra"] = v
	if got := c.Text(v); len(got) > 1024 {
		t.Fatal(len(got))
	}
}
func TestViews(t *testing.T) {
	c := Context{Enchantments: []string{"minecraft:sharpness"}, TrimPatterns: []string{"minecraft:coast"}, TrimMaterials: []string{"minecraft:gold"}, BannerPatterns: []string{"minecraft:cross"}}
	s := Stack{ID: 1, Count: 1, Added: []Component{
		{6, fixture(6)}, {11, append([]byte{1}, fixture(6)...)}, {13, []byte{1, 0, 3}}, {4, nil}, {14, []byte{1, 1, 2, 1, 0, 0, 0, 0}}, {15, []byte{1, 1, 2, 1, 0, 0, 0, 0}}, {48, fixture(48)}, {59, fixture(59)}, {75, fixture(75)}, {78, fixture(78)}, {49, []byte{8}}, {58, fixture(58)}, {72, []byte{2, 1, 2, 1, 0, 0, 0, 0, 0, 1, 0}},
	}}
	got, err := c.Bedrock(s, 4)
	if err != nil {
		t.Fatal(err)
	}
	tag := got.Stack.NBTData
	if tag["Unbreakable"] != byte(1) || tag["map_uuid"] != int64(8) || tag["customColor"] != int32(1) || tag["title"] != "x" || tag["author"] != "y" {
		t.Fatal(tag)
	}
	if tag["display"].(map[string]any)["Name"] != "x" || tag["Trim"].(map[string]any)["Material"] != "gold" || tag["ench"].([]map[string]any)[0]["id"] != int16(9) || tag["Patterns"].([]map[string]any)[0]["Pattern"] != "cr" || tag["Items"].([]map[string]any)[0]["Name"] != "minecraft:stone" {
		t.Fatal(tag)
	}
	if got.Stack.CanBePlacedOn[0] != "minecraft:stone" || got.Stack.CanBreak[0] != "minecraft:stone" {
		t.Fatal(got.Stack)
	}
	var buf bytes.Buffer
	p.NewWriter(&buf, 0).ItemInstance(&got)
	var read p.ItemInstance
	p.NewReader(&buf, 0, true).ItemInstance(&read)
	if read.Stack.NBTData["Fireworks"] == nil || buf.Len() != 0 {
		t.Fatal(read)
	}
	id, _ := JavaID("minecraft:bundle")
	b, err := c.Bundle(Stack{ID: id, Count: 1, Added: []Component{{53, []byte{2, 1, 1, 0, 0, 2, 2, 0, 0}}}}, 8, []int32{12, 13})
	if err != nil || len(b.Content) != 64 || b.Content[0].StackNetworkID != 13 || b.Content[1].StackNetworkID != 12 {
		t.Fatal(b, err)
	}
}
func FuzzDecode(f *testing.F) {
	for i := range table.Components {
		f.Add(append([]byte{1, 1, 1, 0, byte(i)}, fixture(int32(i))...))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _ = DecodeDelimited(data)
		_, _, _ = DecodeTemplate(data)
		_, _, _ = DecodeCost(data)
		s, n, err := Decode(data)
		if err == nil {
			if n > len(data) || n == 0 {
				t.Fatal(n)
			}
			b, err := Encode(s)
			if err != nil {
				t.Fatal(err)
			}
			if _, size, err := Decode(b); err != nil || size != len(b) {
				t.Fatal(err)
			}
			c := Context{}
			_, _ = c.Hash(s)
			if v, err := c.Bedrock(s, 1); err == nil {
				var buf bytes.Buffer
				p.NewWriter(&buf, 0).ItemInstance(&v)
			}
		}
		if h, _, err := DecodeHashed(data); err == nil {
			if _, err := EncodeHashed(h); err != nil {
				t.Fatal(err)
			}
		}
	})
}
func BenchmarkSlot(b *testing.B) {
	c := Context{}
	data := []byte{1, 1, 3, 0, 3, 200, 1, 4, 6, 8, 0, 3, 97, 98, 99}
	b.ReportAllocs()
	for b.Loop() {
		s, _, err := Decode(data)
		if err != nil {
			b.Fatal(err)
		}
		if _, err = c.Bedrock(s, 1); err != nil {
			b.Fatal(err)
		}
	}
}

func TestHeadTexture(t *testing.T) {
	id, _ := JavaID("minecraft:player_head")
	raw := append([]byte{0, 0, 0, 1, 8}, []byte("textures")...)
	raw = append(raw, 1, 'X', 0, 1, 1, 'Y', 0, 0, 0)
	stack := Stack{ID: id, Count: 1, Added: []Component{{73, raw}}}
	if HeadTexture(stack) != "X" {
		t.Fatal("missing texture")
	}
	stack.ID = 1
	if HeadTexture(stack) != "" {
		t.Fatal("non-head texture")
	}
}

func TestCreativePresets(t *testing.T) {
	c := Context{}
	for _, name := range enchantments {
		c.Enchantments = append(c.Enchantments, "minecraft:"+name)
	}
	for _, name := range horns {
		c.Instruments = append(c.Instruments, "minecraft:"+name)
	}
	for name := range bannerCodes {
		c.BannerPatterns = append(c.BannerPatterns, "minecraft:"+name)
	}
	for _, id := range []uint32{0, 2016, ^uint32(0)} {
		if _, ok := c.CreativePreset(id); ok {
			t.Fatal(id)
		}
	}
	catalogue := c.CreativeContent()
	checkCreativeGroups(t, c, catalogue)
	if len(catalogue.Items) != 2004 || len(catalogue.Groups) != 124 {
		t.Fatal(len(catalogue.Items), len(catalogue.Groups))
	}
	for _, entry := range catalogue.Items {
		s, ok := c.CreativePreset(entry.CreativeItemNetworkID)
		if !ok {
			t.Fatal("unavailable preset", entry.CreativeItemNetworkID)
		}
		if s.Count != 1 || s.MaxCount() < 1 || JavaName(s.ID) == "minecraft:debug_stick" {
			t.Fatal(s)
		}
		if _, err := c.Hash(s); err != nil {
			t.Fatal(entry.CreativeItemNetworkID, s, err)
		}
		if _, err := EncodeDelimited(s); err != nil {
			t.Fatal(entry.CreativeItemNetworkID, s, err)
		}
		item, err := c.Bedrock(s, 1)
		if err != nil || item.Stack.ItemType != entry.Item.ItemType || item.Stack.BlockRuntimeID != entry.Item.BlockRuntimeID {
			t.Fatal(entry.CreativeItemNetworkID, s, item, err)
		}
	}
}

func TestHeadOwner(t *testing.T) {
	id, _ := JavaID("minecraft:player_head")
	owner := [16]byte{0: 2, 15: 3}
	for _, prefix := range [][]byte{{1}, {0, 0, 1}} {
		raw := append(prefix, owner[:]...)
		if prefix[0] == 1 {
			raw = append(raw, 1, 'X')
		}
		raw = append(raw, 0, 0, 0, 0, 0)
		stack := Stack{ID: id, Count: 1, Added: []Component{{73, raw}}}
		if texture, got := HeadProfile(stack); texture != "" || got != owner {
			t.Fatal(texture, got)
		}
	}
}

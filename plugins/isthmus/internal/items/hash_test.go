package items

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func TestHashOps(t *testing.T) {
	// Computed with the pinned server jar's HashOps.CRC32C_INSTANCE.
	cases := []struct {
		v    any
		want uint32
	}{
		{int32(200), 0x8f57889a}, {map[string]any{}, 0xc574b4c8}, {"a𐀀", 0xf607a71d}, {map[string]any{"minecraft:sharpness": int32(3)}, 0x55f77bbd}, {true, 0xc336cec2}, {array{11, []byte{0, 0, 0, 1, 255, 255, 255, 254}}, 0xfaff5235},
	}
	for _, tc := range cases {
		if got, ok := hashValue(tc.v); !ok || got != tc.want {
			t.Fatalf("%v: %x", tc.v, got)
		}
	}
}
func TestHashedStack(t *testing.T) {
	s := Stack{ID: 1, Count: 2, Added: []Component{{3, []byte{200, 1}}, {13, []byte{1, 0, 3}}}, Removed: []int32{11}}
	c := Context{}
	if _, err := c.Hash(s); !errors.Is(err, ErrNoHash) {
		t.Fatal(err)
	}
	c.Enchantments = []string{"minecraft:sharpness"}
	hash, err := c.Hash(s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeHashed(hash)
	if err != nil || !bytes.Equal(b, []byte{1, 1, 2, 2, 3, 0x8f, 0x57, 0x88, 0x9a, 13, 0x55, 0xf7, 0x7b, 0xbd, 1, 11}) {
		t.Fatal(b, err)
	}
	got, n, err := DecodeHashed(append(b, 11))
	if err != nil || n != len(b) || !reflect.DeepEqual(got, hash) {
		t.Fatal(got, n, err)
	}
	for i := range b {
		if _, _, err := DecodeHashed(b[:i]); err == nil {
			t.Fatal(i)
		}
	}
}

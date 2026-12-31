package java

import (
	"bufio"
	"bytes"
	"testing"
)

// A 384-block dimension, with 4-bit terrain sections and single-value air above.
func benchmarkColumn(terrain int) packet {
	var sections packet
	for y := range 24 {
		if y < terrain {
			sections = append(sections, 4, 0, 0, 0, 4, 4, 0, 1, 2, 3)
			for i := range 256 {
				var word int64
				if i < 64 {
					word = 0x1111111111111111 * int64((i/16)%3+1)
				}
				sections.long(word)
			}
		} else {
			sections = append(sections, 0, 0, 0, 0, 0, 0)
		}
		sections = append(sections, 0, 1)
	}
	p := make(packet, 9)
	p.vi(int32(len(sections)))
	p = append(p, sections...)
	return append(p, 0, 0, 0, 0, 0, 0, 0)
}

func BenchmarkColumn(b *testing.B) {
	for name, n := range map[string]int{"Flat": 1, "Terrain": 9} {
		b.Run(name, func(b *testing.B) {
			body := benchmarkColumn(n)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := (&reader{b: body}).column(384, 68); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCompressedFrame(b *testing.B) {
	data, err := frame(benchmarkColumn(9), 256)
	if err != nil {
		b.Fatal(err)
	}
	var src bytes.Reader
	var frames frameReader
	in := bufio.NewReader(&src)
	b.ReportAllocs()
	for b.Loop() {
		src.Reset(data)
		in.Reset(&src)
		if _, err := frames.read(in, 256); err != nil {
			b.Fatal(err)
		}
	}
}

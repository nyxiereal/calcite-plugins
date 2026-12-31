package skin

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newCache(t *testing.T, dir string, transport roundTrip) *Cache {
	t.Helper()
	cache, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	cache.client.Transport = transport
	t.Cleanup(func() { cache.Close() })
	return cache
}
func property(url, cape string) string {
	return base64.StdEncoding.EncodeToString(fmt.Appendf(nil, `{"textures":{"SKIN":{"url":%q,"metadata":{"model":"slim"}},"CAPE":{"url":%q}}}`, url, cape))
}
func texture(t *testing.T, w, h int) []byte {
	t.Helper()
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	src.SetNRGBA(0, 0, color.NRGBA{19, 23, 200, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func reply(b []byte) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}
}

func receive(t *testing.T, ch <-chan protocol.Skin) protocol.Skin {
	t.Helper()
	select {
	case s, ok := <-ch:
		if !ok || len(s.SkinData) == 0 {
			t.Fatal("missing response")
		}
		if _, ok = <-ch; ok {
			t.Fatal("extra skin")
		}
		return s
	case <-time.After(2 * time.Second):
		t.Fatal("missing skin")
	}
	return protocol.Skin{}
}

func TestSharedTexture(t *testing.T) {
	dir := t.TempDir()
	skin, cape := texture(t, 64, 32), texture(t, 22, 17)
	started, release := make(chan struct{}), make(chan struct{})
	var images, capes atomic.Int32
	c := newCache(t, dir, func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "textures.minecraft.net" || req.URL.Scheme != "https" || req.URL.RawQuery != "" {
			t.Error("wrong texture request")
		}
		if strings.HasSuffix(req.URL.Path, "b") {
			capes.Add(1)
			return reply(cape), nil
		}
		if images.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return reply(skin), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})
	const prefix = "http://textures.minecraft.net/texture/"
	value := property(prefix+strings.Repeat("a", 64), prefix+strings.Repeat("b", 63))
	ctx, cancel := context.WithCancel(t.Context())
	ch := c.Request(ctx, value)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	waiting := make([]<-chan protocol.Skin, 20)
	for i := range waiting {
		waiting[i] = c.Request(t.Context(), value)
	}
	cancel()
	if receive(t, ch).SkinID != Default().SkinID {
		t.Fatal("cancelled request returned custom skin")
	}
	close(release)
	for _, ch := range waiting {
		s := receive(t, ch)
		if s.ArmSize != protocol.ArmSizeSlim || s.SkinImageHeight != 32 || len(s.CapeData) != 64*32*4 || s.CapeData[0] != 19 || s.SkinData[0] != 19 {
			t.Fatal("lost slim model, legacy skin or cape")
		}
		s.SkinData[0] = 0
	}
	if images.Load() != 1 || capes.Load() != 1 {
		t.Fatal("shared downloads", images.Load(), capes.Load())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c = newCache(t, dir, func(*http.Request) (*http.Response, error) { t.Error("miss after restart"); return nil, io.EOF })
	if s := receive(t, c.Request(t.Context(), value)); s.SkinData[0] != 19 || len(s.CapeData) == 0 {
		t.Fatal("failed to restore textures")
	}
}

func TestRestrictedTextures(t *testing.T) {
	var calls atomic.Int32
	c := newCache(t, "", func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://elsewhere.invalid/file"}}, Body: http.NoBody}, nil
	})
	id := strings.Repeat("a", 64)
	for _, url := range []string{"http://127.0.0.1/texture/", "https://textures.minecraft.net:80/texture/", "https://textures.minecraft.net@elsewhere.invalid/texture/", "file:///texture/", "https://textures.minecraft.net/texture/../"} {
		if receive(t, c.Request(t.Context(), property(url+id, ""))).SkinID != Default().SkinID {
			t.Fatal("invalid URL")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unsafe request")
	}
	value := property("https://textures.minecraft.net/texture/"+id, "")
	if receive(t, c.Request(t.Context(), value)).SkinID != Default().SkinID || calls.Load() != 1 {
		t.Fatal("followed redirect")
	}
	for _, bad := range [][]byte{texture(t, 129, 64), texture(t, 64, 65), make([]byte, maxPNG+1), {1}} {
		if decodePNG(bad) != nil {
			t.Fatal("decoded invalid image")
		}
	}
}

func TestCloseDuringRequest(t *testing.T) {
	started := make(chan struct{})
	c := newCache(t, "", func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	value := property("https://textures.minecraft.net/texture/"+strings.Repeat("a", 64), "")
	result := c.Request(t.Context(), value)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	c.Close()
	for _, ch := range []<-chan protocol.Skin{result, c.Request(t.Context(), value)} {
		if receive(t, ch).SkinID != Default().SkinID {
			t.Fatal("missing fallback")
		}
	}
}

func TestFailedCapeKeepsSkin(t *testing.T) {
	img := texture(t, 64, 32)
	c := newCache(t, "", func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "b") {
			return nil, io.EOF
		}
		return reply(img), nil
	})
	const base = "https://textures.minecraft.net/texture/"
	s := receive(t, c.Request(t.Context(), property(base+strings.Repeat("a", 64), base+strings.Repeat("b", 64))))
	if s.SkinData[0] != 19 || len(s.CapeData) != 0 {
		t.Fatal("lost skin on cape failure")
	}
}

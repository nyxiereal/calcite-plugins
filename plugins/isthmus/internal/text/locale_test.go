package text

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
)

func language(local, english map[string]string) Language {
	l := Language{new(dictionary), new(dictionary)}
	l.local.data.Store(&local)
	l.english.data.Store(&english)
	return l
}

func TestTranslation(t *testing.T) {
	l := language(map[string]string{"gameMode.changed": "Tryb: %s", "gameMode.creative": "Twórczy", "key.jump": "Skok", "item.minecraft.diamond": "Klejnot"}, map[string]string{"entity.minecraft.cat": "Cat"})
	mode := map[string]any{"translate": "gameMode.changed", "with": []any{map[string]any{"translate": "gameMode.creative"}}}
	if got := l.Message(mode).Message; got != "Tryb: Twórczy" {
		t.Fatal(got)
	}
	if got := (Language{}).Plain(mode); got != "Game mode changed to Creative" {
		t.Fatal(got)
	}
	ctx := items.Context{Render: l.Plain}
	parts := []any{map[string]any{"translate": "item.minecraft.diamond"}, " ", map[string]any{"translate": "entity.minecraft.cat"}, " ", map[string]any{"keybind": "key.jump"}}
	if got := ctx.Text(parts); got != "Klejnot Cat Skok" {
		t.Fatal(got)
	}
	for k, want := range map[string]string{"advancements.story.mine_diamond.title": "Mine diamond", "item.minecraft.iron_sword": "Iron sword", "myPack:foo.bar_baz": "My Pack foo bar baz"} {
		if got := l.Plain(map[string]any{"translate": k}); got != want {
			t.Fatalf("%s: %q", k, got)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func newCatalog(t *testing.T) *catalog {
	return &catalog{ctx: t.Context(), dir: t.TempDir(), log: func(line string) { t.Error(line) }, workers: make(chan struct{}, 3), entries: map[string]*dictionary{}, client: &http.Client{Timeout: 20 * time.Second}}
}

func TestAsyncLocale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCatalog(t)
		english := map[string]string{"key.jump": "Jump"}
		c.entries["en_us"] = &dictionary{}
		c.entries["en_us"].data.Store(&english)
		data := `{"key.jump":"Skok"}`
		hash := fmt.Sprintf("%x", sha1.Sum([]byte(data)))
		c.index = map[string]asset{"minecraft/lang/pl_pl.json": {Hash: hash, Size: len(data)}}
		started, release := make(chan struct{}), make(chan struct{})
		c.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(r.URL.Path, hash) {
				return nil, errors.New("unexpected request")
			}
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
		})
		ctx := context.WithValue(t.Context(), catalogKey{}, c)
		l := For(ctx, "pl-PL")
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("no locale request")
		}
		if For(ctx, "pl_pl") != l || For(ctx, "../pl_pl").local != l.english {
			t.Fatal("locale isolation")
		}
		key := map[string]any{"keybind": "key.jump"}
		if l.Plain(key) != "Jump" {
			t.Fatal("missing fallback during download")
		}
		close(release)
		synctest.Wait()
		if l.Plain(key) != "Skok" {
			t.Fatal("locale not published")
		}
		if For(ctx, "en_US").Plain(key) != "Jump" {
			t.Fatal("language leaked")
		}
	})
}

func TestRejectCorruptFiles(t *testing.T) {
	c := newCatalog(t)
	c.vanilla = filepath.Join(c.dir, "vanilla.data")
	if err := os.WriteFile(c.vanilla, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(c.dir, "en_us.json")
	if err := os.WriteFile(dest, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	requested := false
	c.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		requested = req.Header.Get("Range") == "bytes=14956615-15069106"
		return &http.Response{StatusCode: 206, Body: io.NopCloser(strings.NewReader(strings.Repeat("X", englishSize)))}, nil
	})
	if _, err := c.load("en_us"); err == nil || !requested {
		t.Fatal("corrupt language accepted or wrong range")
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != "{}" {
		t.Fatal("overwrote the cache")
	}
}

func TestVanillaEnglish(t *testing.T) {
	path := os.Getenv("ISTHMUS_EN_US")
	if path == "" {
		t.Skip("set ISTHMUS_EN_US to the extracted 26.4.1 en_us.json")
	}
	data, err := os.ReadFile(path)
	if err != nil || !matches(data, englishHash) {
		t.Fatalf("expected 26.4.1 en_us.json: %v", err)
	}
	var table map[string]string
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}
	l := language(table, table)
	token := regexp.MustCompile(`%%|%(?:[0-9]+\$)?s`)
	args := make([]any, 16)
	for i := range args {
		args[i] = "ARG"
	}
	for key, pattern := range table {
		p := l.Message(map[string]any{"translate": key, "with": args})
		// Escaped percent signs can intentionally produce a literal %s in translation.test.escape.
		want := token.ReplaceAllStringFunc(pattern, func(s string) string {
			if s == "%%" {
				return "%"
			}
			return "ARG"
		})
		if p.NeedsTranslation || p.Message == key || p.Message != want {
			t.Errorf("%s: got %q want %q", key, p.Message, want)
		}
	}
	t.Logf("rendered %d keys", len(table))
}

func TestMojangAssets(t *testing.T) {
	if os.Getenv("ISTHMUS_MOJANG") == "" {
		t.Skip("set ISTHMUS_MOJANG to check the pinned Mojang downloads")
	}
	c := newCatalog(t)
	en, err := c.load("en_us")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := c.load("pl_pl")
	if err != nil {
		t.Fatal(err)
	}
	if pl["gameMode.creative"] == "" || pl["gameMode.creative"] == en["gameMode.creative"] {
		t.Fatal("missing translation")
	}
	c.client.Transport = transport(func(*http.Request) (*http.Response, error) { return nil, errors.New("cache miss") })
	c.index = nil
	for _, code := range []string{"en_us", "pl_pl"} {
		table, err := c.load(code)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("loaded %s offline with %d entries", code, len(table))
	}
	if vanilla := os.Getenv("ISTHMUS_VANILLA"); vanilla != "" {
		c.vanilla = vanilla
		c.dir = t.TempDir()
		if _, err := c.load("en_us"); err != nil {
			t.Fatal(err)
		}
	}
}

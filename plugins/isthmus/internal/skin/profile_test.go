package skin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func TestLinkedProfile(t *testing.T) {
	id := uuid.New()
	compact := strings.ReplaceAll(id.String(), "-", "")
	value := base64.StdEncoding.EncodeToString(fmt.Appendf(nil, `{"profileId":%q,"textures":{"SKIN":{"url":"http://textures.minecraft.net/texture/%s"}}}`, compact, strings.Repeat("a", 64)))
	signed := model.Property{Name: "textures", Value: value, Signature: base64.StdEncoding.EncodeToString([]byte("fixture"))}
	body := func(who string, p model.Property) []byte {
		b, err := json.Marshal(map[string]any{"id": who, "properties": []map[string]string{{"name": p.Name, "value": p.Value, "signature": p.Signature}}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	valid := body(compact, signed)
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		c := newCache(t, "", func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://sessionserver.mojang.com/session/minecraft/profile/"+compact+"?unsigned=false" {
				t.Error("wrong profile URL")
			}
			calls.Add(1)
			<-time.After(3 * time.Second)
			return reply(valid), nil
		})
		start := time.Now()
		if got := c.Properties(t.Context(), id); len(got) != 0 || time.Since(start) != 2*time.Second {
			t.Fatal("lookup held up login")
		}
		got := c.Properties(t.Context(), id)
		if len(got) != 1 || got[0] != signed {
			t.Fatal("missing property")
		}
		got[0].Name = "changed"
		if c.Properties(t.Context(), id)[0] != signed || calls.Load() != 1 {
			t.Fatal("cache not reused or mutated")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if c.Properties(ctx, id) != nil {
			t.Fatal("ignored cancellation")
		}
	})
	other := uuid.New().String()
	for _, data := range [][]byte{body(other, signed), body(compact, model.Property{Name: "textures", Value: value}), body(other, model.Property{Name: "textures", Value: "invalid!", Signature: signed.Signature}), make([]byte, 33<<10)} {
		c := newCache(t, "", func(*http.Request) (*http.Response, error) { return reply(data), nil })
		if c.Properties(t.Context(), id) != nil || c.Properties(t.Context(), uuid.MustParse(other)) != nil {
			t.Fatal("accepted invalid or mismatched property")
		}
	}
}

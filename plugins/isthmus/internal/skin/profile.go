package skin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

type profile struct {
	ready   chan struct{}
	expires time.Time
	texture model.Property
}

// Properties returns the signed textures of a linked Java account. A slow
// lookup can warm the cache, but holds a login for at most two seconds.
func (c *Cache) Properties(ctx context.Context, id uuid.UUID) []model.Property {
	if id == uuid.Nil || ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil
	}
	p := c.profiles[id]
	if p == nil || (!p.expires.IsZero() && time.Now().After(p.expires)) {
		if c.lookups >= 8 {
			c.mu.Unlock()
			return nil
		}
		if len(c.profiles) >= 256 && p == nil {
			for key, v := range c.profiles {
				if !v.expires.IsZero() {
					delete(c.profiles, key)
					break
				}
			}
		}
		p = &profile{ready: make(chan struct{})}
		c.profiles[id] = p
		c.lookups++
		c.workers.Go(func() {
			texture := c.fetchProfile(id)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.lookups--
			p.texture = texture
			p.expires = time.Now().Add(10 * time.Minute)
			if texture.Name == "" {
				p.expires = time.Now().Add(30 * time.Second)
			}
			close(p.ready)
		})
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil
	case <-c.ctx.Done():
		return nil
	case <-p.ready:
		if p.texture.Name == "" {
			return nil
		}
		return []model.Property{p.texture}
	}
}

func (c *Cache) fetchProfile(id uuid.UUID) model.Property {
	var empty model.Property
	path := "https://sessionserver.mojang.com/session/minecraft/profile/" + strings.ReplaceAll(id.String(), "-", "") + "?unsigned=false"
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, path, nil)
	if err != nil {
		return empty
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return empty
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10+1))
	var result struct {
		ID         string
		Properties []model.Property
	}
	if err != nil || len(data) > 32<<10 || json.Unmarshal(data, &result) != nil || len(result.Properties) > 16 {
		return empty
	}
	if got, err := uuid.Parse(result.ID); err != nil || got != id {
		return empty
	}
	for _, p := range result.Properties {
		if p.Name != "textures" || len(p.Value) > 16<<10 || len(p.Signature) > 2048 {
			continue
		}
		sig, err := base64.StdEncoding.DecodeString(p.Signature)
		if err != nil || len(sig) == 0 {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(p.Value)
		var body struct {
			ProfileID string
			Textures  struct{ Skin struct{ URL string } }
		}
		if err != nil || json.Unmarshal(raw, &body) != nil || !textureURL.MatchString(body.Textures.Skin.URL) {
			continue
		}
		if got, err := uuid.Parse(body.ProfileID); err == nil && got == id {
			return p
		}
	}
	return empty
}

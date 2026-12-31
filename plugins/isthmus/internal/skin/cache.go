package skin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const maxPNG = 128 << 10

var textureURL = regexp.MustCompile("^https?://textures[.]minecraft[.]net/texture/([a-f0-9]{40,64})$")

type Cache struct {
	heads     headCache
	dir       string
	client    *http.Client
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	workers   sync.WaitGroup
	requests  chan struct{}
	downloads chan struct{}
	images    map[string]*image.NRGBA
	pending   map[string]*flight
	profiles  map[uuid.UUID]*profile
	lookups   int
}

type flight struct {
	done chan struct{}
	img  *image.NRGBA
}

// New enables the disk cache when dir is nonempty.
func New(dir string) (*Cache, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Cache{dir: dir, ctx: ctx, cancel: cancel,
		client:   &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		requests: make(chan struct{}, 128), downloads: make(chan struct{}, 8),
		profiles: make(map[uuid.UUID]*profile), images: make(map[string]*image.NRGBA), pending: make(map[string]*flight)}
	c.openHeads()
	return c, nil
}

func (c *Cache) Close() error {
	c.mu.Lock()
	if c.ctx.Err() == nil && c.heads.queue != nil {
		close(c.heads.queue)
	}
	c.cancel()
	c.mu.Unlock()
	c.workers.Wait()
	c.client.CloseIdleConnections()
	return nil
}

// Request always sends one independently owned skin, even on cancellation.
// A stalled download cannot hold up the session or delay another cache hit.
func (c *Cache) Request(ctx context.Context, property string) <-chan protocol.Skin {
	out := make(chan protocol.Skin, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(property) <= 16<<10 && c.ctx.Err() == nil && ctx.Err() == nil {
		select {
		case c.requests <- struct{}{}:
			c.workers.Go(func() {
				defer func() { <-c.requests }()
				s := c.resolve(ctx, property)
				if s.SkinData == nil || ctx.Err() != nil || c.ctx.Err() != nil {
					s = Default()
				}
				out <- s
				close(out)
			})
			return out
		default:
		}
	}
	out <- Default()
	close(out)
	return out
}

func (c *Cache) resolve(ctx context.Context, property string) protocol.Skin {
	var profile struct {
		Textures struct {
			Skin struct {
				URL      string
				Metadata struct{ Model string }
			}
			Cape struct{ URL string }
		}
	}
	raw, err := base64.StdEncoding.DecodeString(property)
	if err != nil || json.Unmarshal(raw, &profile) != nil {
		return protocol.Skin{}
	}
	t := profile.Textures
	img := c.load(ctx, t.Skin.URL)
	if img == nil || img.Rect.Dx() != 64 || (img.Rect.Dy() != 32 && img.Rect.Dy() != 64) {
		return protocol.Skin{}
	}
	var cape *image.NRGBA
	if t.Cape.URL != "" {
		src := c.load(ctx, t.Cape.URL)
		if src == nil {
			return classic(img, nil, t.Skin.Metadata.Model == "slim")
		}
		cape = image.NewNRGBA(image.Rect(0, 0, 64, 32))
		if src.Rect.Dx() == 128 && src.Rect.Dy() == 64 {
			for y := range 32 {
				for x := range 64 {
					cape.SetNRGBA(x, y, src.NRGBAAt(2*x, 2*y))
				}
			}
		} else if src.Rect.Dx() <= 64 && src.Rect.Dy() <= 32 {
			draw.Draw(cape, src.Rect, src, image.Point{}, draw.Src)
		} else {
			cape = nil
		}
	}
	return classic(img, cape, t.Skin.Metadata.Model == "slim")
}

func (c *Cache) load(ctx context.Context, url string) *image.NRGBA {
	match := textureURL.FindStringSubmatch(url)
	if match == nil || ctx.Err() != nil || c.ctx.Err() != nil {
		return nil
	}
	id := match[1]
	c.mu.Lock()
	if img := c.images[id]; img != nil {
		c.mu.Unlock()
		return img
	}
	f := c.pending[id]
	if f == nil {
		if len(c.pending) >= 64 {
			c.mu.Unlock()
			return nil
		}
		f = &flight{done: make(chan struct{})}
		c.pending[id] = f
		// The cache owns the download. One player leaving must not cancel other waiters.
		c.workers.Go(func() {
			img := c.fetch(id)
			c.mu.Lock()
			defer c.mu.Unlock()
			if img != nil {
				if len(c.images) >= 128 {
					for k := range c.images {
						delete(c.images, k)
						break
					}
				}
				c.images[id] = img
			}
			delete(c.pending, id)
			f.img = img
			close(f.done)
		})
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil
	case <-c.ctx.Done():
		return nil
	case <-f.done:
		return f.img
	}
}

func (c *Cache) fetch(id string) *image.NRGBA {
	// Each of 256 disk slots stores one digest and PNG. Check the full digest on collisions.
	path := filepath.Join(c.dir, "texture-"+id[:2]+".bin")
	if c.dir != "" {
		if file, err := os.Open(path); err == nil {
			b, err := io.ReadAll(io.LimitReader(file, maxPNG+66))
			file.Close()
			key, data, ok := bytes.Cut(b, []byte{'\n'})
			if err == nil && ok && string(key) == id {
				if img := decodePNG(data); img != nil {
					return img
				}
			}
		}
	}
	select {
	case c.downloads <- struct{}{}:
		defer func() { <-c.downloads }()
	case <-c.ctx.Done():
		return nil
	}
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, "https://textures.minecraft.net/texture/"+id, nil)
	if err != nil {
		return nil
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxPNG {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPNG+1))
	if err != nil {
		return nil
	}
	img := decodePNG(data)
	if img != nil && c.dir != "" {
		save(path, id, data)
	}
	return img
}

func save(path, id string, data []byte) {
	file, err := os.CreateTemp(filepath.Dir(path), ".texture-*")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append([]byte(id+"\n"), data...))
	if e := file.Close(); err == nil && e == nil {
		_ = os.Rename(file.Name(), path)
	}
}

func decodePNG(b []byte) *image.NRGBA {
	if len(b) > maxPNG {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width > 128 || cfg.Height > 64 {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	dst := image.NewNRGBA(src.Bounds())
	draw.Draw(dst, dst.Rect, src, image.Point{}, draw.Src)
	return dst
}

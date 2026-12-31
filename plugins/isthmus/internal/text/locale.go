package text

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Pinned to the Java 26.4.1 release, like Calcite's vanilla data cache.
// The client JAR stores en_us.json as a single raw DEFLATE stream.
const (
	clientURL      = "https://piston-data.mojang.com/v1/objects/c51ee711a01fe08367403248f57ab6be85b372ac/client.jar"
	indexURL       = "https://piston-meta.mojang.com/v1/packages/da4a23ffdc2e9251e3c2f374ea9ed7b8029a4f6c/36.json"
	indexHash      = "35073ab9ea74b14f7ba02c2ebe47c058e0f54542169ba2df7c111a3e55d6647c"
	englishHash    = "926c80e09323490ccf0388dbb6a29c3805927b07b21ec368b5bc5613aaaabdce"
	compressedHash = "1b579bce114b93ea3fae9cce45607d3feb0b3ff463c1590b4026e38f6d648b65"
	englishOffset  = 14956615
	englishSize    = 112492
	vanillaOffset  = 14950254
	maxFile        = 2 << 20
)

type asset struct {
	Hash string
	Size int
}

type catalog struct {
	ctx          context.Context
	dir, vanilla string
	log          func(string)
	client       *http.Client
	mu           sync.Mutex
	entries      map[string]*dictionary
	workers      chan struct{}
	indexMu      sync.Mutex
	index        map[string]asset
}

type dictionary struct {
	data  atomic.Pointer[map[string]string]
	retry time.Time
}

// Language follows the player's downloads without changing the tables in use by readers.
// Its zero value uses the built-in translations.
type Language struct {
	local, english *dictionary
}

type catalogKey struct{}

// WithLanguages shares one cache across all sessions of this bridge.
func WithLanguages(ctx context.Context, dir string, log func(string)) context.Context {
	c := &catalog{ctx: ctx, dir: dir, vanilla: "cache/vanilla-26.4.1.data", log: log,
		client: &http.Client{Timeout: 15 * time.Second}, entries: make(map[string]*dictionary), workers: make(chan struct{}, 3)}
	c.request("en_us")
	return context.WithValue(ctx, catalogKey{}, c)
}

func For(ctx context.Context, locale string) Language {
	c, _ := ctx.Value(catalogKey{}).(*catalog)
	if c == nil {
		return Language{}
	}
	english := c.request("en_us")
	code := strings.ToLower(strings.ReplaceAll(locale, "-", "_"))
	if code == "nb_no" {
		code = "no_no"
	}
	// Only Bedrock languages may allocate tables or start downloads.
	switch code {
	case "bg_bg", "cs_cz", "da_dk", "de_de", "el_gr", "en_gb", "es_es", "es_mx", "fi_fi", "fr_ca", "fr_fr", "hu_hu", "id_id", "it_it", "ja_jp", "ko_kr", "nl_nl", "no_no", "pl_pl", "pt_br", "pt_pt", "ru_ru", "sk_sk", "sv_se", "tr_tr", "uk_ua", "zh_cn", "zh_tw":
		return Language{c.request(code), english}
	}
	return Language{english, english}
}

func (c *catalog) request(code string) *dictionary {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.entries[code]
	if d == nil {
		d = &dictionary{}
		c.entries[code] = d
	}
	if d.data.Load() != nil || time.Now().Before(d.retry) || c.ctx.Err() != nil {
		return d
	}
	d.retry = time.Now().Add(5 * time.Minute)
	go func() {
		select {
		case c.workers <- struct{}{}:
			defer func() { <-c.workers }()
		case <-c.ctx.Done():
			return
		}
		data, err := c.load(code)
		if err != nil {
			if c.ctx.Err() == nil {
				c.log("Could not load " + code + " translations. Using fallback text. " + err.Error())
			}
			return
		}
		d.data.Store(&data)
	}()
	return d
}

func (c *catalog) load(code string) (map[string]string, error) {
	hash := englishHash
	fetch := c.english
	if code != "en_us" {
		a, err := c.lookup(code)
		if err != nil {
			return nil, err
		}
		hash = a.Hash
		fetch = func() ([]byte, error) {
			return c.download("https://resources.download.minecraft.net/"+hash[:2]+"/"+hash, 0, a.Size)
		}
	}
	data, err := c.cached(code+".json", hash, fetch)
	if err != nil {
		return nil, err
	}
	var values map[string]string
	err = json.Unmarshal(data, &values)
	return values, err
}

func (c *catalog) lookup(code string) (asset, error) {
	c.indexMu.Lock()
	defer c.indexMu.Unlock()
	if c.index == nil {
		data, err := c.cached("index.json", indexHash, func() ([]byte, error) { return c.download(indexURL, 0, 626816) })
		if err != nil {
			return asset{}, err
		}
		var index struct{ Objects map[string]asset }
		if err := json.Unmarshal(data, &index); err != nil {
			return asset{}, err
		}
		c.index = make(map[string]asset)
		for name, a := range index.Objects {
			if strings.HasPrefix(name, "minecraft/lang/") {
				c.index[name] = a
			}
		}
	}
	a := c.index["minecraft/lang/"+code+".json"]
	if len(a.Hash) != 40 || a.Size < 1 || a.Size > maxFile {
		return asset{}, errors.New("missing language asset")
	}
	return a, nil
}

func (c *catalog) english() ([]byte, error) {
	buf := make([]byte, englishSize)
	if f, err := os.Open(c.vanilla); err == nil {
		_, err = f.ReadAt(buf, englishOffset-vanillaOffset)
		f.Close()
		if err == nil && matches(buf, compressedHash) {
			return inflate(buf)
		}
	}
	buf, err := c.download(clientURL, englishOffset, englishSize)
	if err != nil {
		return nil, err
	}
	if !matches(buf, compressedHash) {
		return nil, errors.New("invalid language archive")
	}
	return inflate(buf)
}

func inflate(data []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(data))
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxFile))
}

func (c *catalog) download(url string, offset, size int) ([]byte, error) {
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+size-1))
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK && offset > 0 {
		// Some HTTP caches ignore Range.
		if _, err := io.CopyN(io.Discard, resp.Body, int64(offset)); err != nil {
			return nil, err
		}
	} else if resp.StatusCode != http.StatusOK && !(offset > 0 && resp.StatusCode == http.StatusPartialContent) {
		return nil, fmt.Errorf("Mojang HTTP status %d", resp.StatusCode)
	}
	b := make([]byte, size)
	_, err = io.ReadFull(resp.Body, b)
	return b, err
}

func matches(b []byte, hash string) bool {
	// Mojang's asset index supplies SHA-1 for individual locales.
	if len(hash) == 40 {
		return fmt.Sprintf("%x", sha1.Sum(b)) == hash
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)) == hash
}

func (c *catalog) cached(name, hash string, fetch func() ([]byte, error)) ([]byte, error) {
	path := filepath.Join(c.dir, name)
	if f, err := os.Open(path); err == nil {
		data, err := io.ReadAll(io.LimitReader(f, maxFile))
		f.Close()
		if err == nil && matches(data, hash) {
			return data, nil
		}
	}
	data, err := fetch()
	if err != nil {
		return nil, err
	}
	if !matches(data, hash) {
		return nil, errors.New("invalid language file hash")
	}
	if err := save(path, data); err != nil {
		c.log("Cannot cache " + name + ". " + err.Error())
	}
	return data, nil
}

func save(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".lang-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

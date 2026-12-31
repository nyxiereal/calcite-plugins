// Package link resolves verified Bedrock XUIDs to Floodgate's linked Java accounts.
package link

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

type State uint8

const (
	Unknown State = iota
	NotLinked
	Linked
)

type Result struct {
	State State
	UUID  uuid.UUID
	Name  string
}

type Options struct {
	// LocalFile is a JSON array of {bedrock_id,java_id,java_name} records. Local links win.
	LocalFile string
	// CacheFile persists confirmed global answers for use during outages.
	CacheFile     string
	DisableGlobal bool
}

type record struct {
	XUID uint64 `json:"bedrock_id"`
	UUID string `json:"java_id"`
	Name string `json:"java_name"`
}

var validName = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)

func (v record) result() Result {
	id, err := uuid.Parse(v.UUID)
	if err != nil || len(v.UUID) != 36 || id == uuid.Nil || id.Variant() != uuid.RFC4122 || id.Version() != 4 || !validName.MatchString(v.Name) || v.XUID == 0 || v.XUID > math.MaxInt64 {
		return Result{}
	}
	return Result{Linked, id, v.Name}
}

const maxEntries = 4096
const maxAge = 7 * 24 * time.Hour

type diskRecord struct {
	record
	Checked  int64 `json:"checked_at"`
	Unlinked bool  `json:"unlinked,omitempty"`
}
type lookup struct {
	done   chan struct{}
	result Result
}

type entry struct {
	Result
	checked  time.Time
	fromDisk bool
}

type Resolver struct {
	options   Options
	client    *http.Client
	base      string
	local     map[uint64]Result
	localInfo os.FileInfo
	mu        sync.Mutex
	cache     map[uint64]entry
	pending   map[uint64]*lookup
}

func New(o Options) (*Resolver, error) {
	r := &Resolver{options: o, base: "https://api.geysermc.org/v2/link/bedrock/",
		client: &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		cache:  make(map[uint64]entry), pending: make(map[uint64]*lookup),
	}
	if o.LocalFile != "" {
		err := r.reload()
		if err != nil {
			return nil, err
		}
	}
	if o.CacheFile != "" && !o.DisableGlobal {
		if o.LocalFile != "" && filepath.Clean(o.LocalFile) == filepath.Clean(o.CacheFile) {
			return nil, errors.New("link cache and local links must use different files")
		}
		cache, err := loadCache(o.CacheFile)
		if err == nil {
			r.cache = cache
		} else if !errors.Is(err, os.ErrNotExist) {
			log.Print("Cannot read the account link cache. Starting with an empty cache.")
		}
	}
	return r, nil
}

// Lookup returns Unknown on failure unless a previously confirmed link is available.
// Never join as the unlinked profile on Unknown.
func (r *Resolver) Lookup(ctx context.Context, xuid uint64) Result {
	if xuid == 0 || xuid > math.MaxInt64 {
		return Result{}
	}
	r.mu.Lock()
	if r.options.LocalFile != "" {
		if err := r.reload(); err != nil {
			log.Print("Cannot reload local account links. Keeping the last valid file.")
		}
		if v, ok := r.local[xuid]; ok {
			r.mu.Unlock()
			return v
		}
	}
	if r.options.DisableGlobal {
		r.mu.Unlock()
		return Result{State: NotLinked}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	old := r.cache[xuid]
	if !old.fromDisk && time.Since(old.checked) < time.Minute {
		r.mu.Unlock()
		return old.Result
	}
	if f := r.pending[xuid]; f != nil {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return old.fallback()
		case <-f.done:
			return f.result
		}
	}
	if len(r.pending) >= 32 {
		r.mu.Unlock()
		return old.fallback()
	}
	f := &lookup{done: make(chan struct{})}
	r.pending[xuid] = f
	r.mu.Unlock()
	result := r.fetch(ctx, xuid)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, xuid)
	defer close(f.done)
	if result.State == Unknown {
		f.result = old.fallback()
		return f.result
	}
	f.result = result
	if len(r.cache) >= maxEntries && old.State == Unknown {
		var victim uint64
		for k, v := range r.cache {
			if victim == 0 || v.checked.Before(r.cache[victim].checked) {
				victim = k
			}
		}
		delete(r.cache, victim)
	}
	r.cache[xuid] = entry{Result: result, checked: time.Now()}
	if r.options.CacheFile != "" {
		if err := r.save(); err != nil {
			log.Print("Cannot save the account link cache. Using the confirmed answer in memory.")
		}
	}
	return result
}

func (e entry) fallback() Result {
	if age := time.Since(e.checked); age >= 0 && age < maxAge {
		return e.Result
	}
	return Result{}
}

func (r *Resolver) fetch(ctx context.Context, xuid uint64) Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+strconv.FormatUint(xuid, 10), nil)
	if err != nil {
		return Result{}
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return Result{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(data) > 4096 {
		return Result{}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return Result{}
	}
	// Only an empty object means unlinked. Even a 404 is an API error.
	if len(fields) == 0 {
		return Result{State: NotLinked}
	}
	var v record
	if json.Unmarshal(data, &v) != nil || v.XUID != xuid {
		return Result{}
	}
	return v.result()
}

func readFile(path string, into any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 1<<20 || json.Unmarshal(data, into) != nil {
		return errors.New("invalid link file")
	}
	return nil
}

func (r *Resolver) reload() error {
	path := r.options.LocalFile
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if prev := r.localInfo; prev != nil && os.SameFile(prev, info) && prev.Size() == info.Size() && prev.ModTime() == info.ModTime() {
		return nil
	}
	var list []record
	if err := readFile(path, &list); err != nil {
		return err
	}
	if list == nil || len(list) > maxEntries {
		return errors.New("invalid local links")
	}
	results := make(map[uint64]Result, len(list))
	for _, v := range list {
		result := v.result()
		if result.State != Linked || results[v.XUID].State != Unknown {
			return errors.New("invalid or duplicate local account link")
		}
		results[v.XUID] = result
	}
	r.local = results
	r.localInfo = info
	return nil
}

func loadCache(path string) (map[uint64]entry, error) {
	var list []diskRecord
	if err := readFile(path, &list); err != nil {
		return nil, err
	}
	if list == nil || len(list) > maxEntries {
		return nil, errors.New("invalid link cache")
	}
	cache := make(map[uint64]entry, len(list))
	for _, v := range list {
		result := v.result()
		if v.Unlinked && v.Name == "" && v.UUID == "" {
			result = Result{State: NotLinked}
		} else if v.Unlinked {
			return nil, errors.New("conflicting link states")
		}
		checked := time.Unix(v.Checked, 0)
		if v.XUID == 0 || v.XUID > math.MaxInt64 || result.State == Unknown || cache[v.XUID].State != Unknown || checked.After(time.Now()) {
			return nil, errors.New("invalid cached account")
		}
		if time.Since(checked) < maxAge {
			cache[v.XUID] = entry{Result: result, checked: checked, fromDisk: true}
		}
	}
	return cache, nil
}

func (r *Resolver) save() error {
	path := r.options.CacheFile
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".links-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	list := make([]diskRecord, 0, len(r.cache))
	for xuid, v := range r.cache {
		item := diskRecord{record: record{XUID: xuid}, Checked: v.checked.Unix(), Unlinked: v.State == NotLinked}
		if v.State == Linked {
			item.Name, item.UUID = v.Name, v.UUID.String()
		}
		list = append(list, item)
	}
	err = json.NewEncoder(f).Encode(list)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

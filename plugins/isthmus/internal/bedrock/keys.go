package bedrock

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/sandertv/gophertunnel/minecraft/service"
)

// The library refreshes only on a miss. Replace the whole set hourly as well
// so a retired signing key cannot remain trusted indefinitely.
type signingKeys struct {
	algorithms []jose.SignatureAlgorithm
	url        string
	mu         sync.Mutex
	keys       jose.JSONWebKeySet
	next       time.Time
	last       time.Time
	loading    *keyRefresh
	wake       chan struct{}
	stopped    chan struct{}
}

type keyRefresh struct {
	done chan struct{}
	err  error
}

func (a *authenticator) maintain(ctx context.Context, discover func(context.Context) (*oidc.IDTokenVerifier, *signingKeys, error)) {
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, time.Minute) {
		attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
		v, keys, err := discover(attempt)
		if err == nil {
			keys.keys, err = fetchKeys(attempt, keys.url)
		}
		cancel()
		if err == nil {
			keys.last = time.Now()
			keys.next = keys.last.Add(time.Minute)
			keys.wake = make(chan struct{}, 1)
			keys.stopped = make(chan struct{})
			a.verifier.Store(v)
			keys.run(ctx)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// Only this listener-owned worker performs I/O. A disappearing HTTP client
// can stop waiting, but cannot cancel another player's key refresh.
func (s *signingKeys) run(ctx context.Context) {
	defer close(s.stopped)
	for ctx.Err() == nil {
		s.mu.Lock()
		wait := max(time.Until(s.last.Add(time.Hour)), time.Until(s.next))
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(wait):
		}
		s.mu.Lock()
		if s.loading == nil {
			s.loading = &keyRefresh{done: make(chan struct{})}
		} else {
			select {
			case <-s.wake:
			default:
			}
		}
		f := s.loading
		s.mu.Unlock()
		set, err := fetchKeys(ctx, s.url)
		s.mu.Lock()
		if err == nil {
			s.keys = set
			s.last = time.Now()
		}
		s.next = time.Now().Add(time.Minute)
		f.err = err
		close(f.done)
		s.loading = nil
		s.mu.Unlock()
	}
}

func discoverKeys(ctx context.Context) (*oidc.IDTokenVerifier, *signingKeys, error) {
	discovery, err := service.Default(ctx)
	if err != nil {
		return nil, nil, err
	}
	var env service.AuthorizationEnvironment
	if err = discovery.Environment(&env); err != nil {
		return nil, nil, err
	}
	var cfg oidc.ProviderConfig
	if err = readService(ctx, env.Issuer.JoinPath("/.well-known/openid-configuration").String(), &cfg); err != nil {
		return nil, nil, err
	}
	if len(cfg.Algorithms) == 0 {
		cfg.Algorithms = []string{oidc.RS256}
	}
	keys := &signingKeys{url: cfg.JWKSURL}
	for _, alg := range cfg.Algorithms {
		keys.algorithms = append(keys.algorithms, jose.SignatureAlgorithm(alg))
	}
	return oidc.NewVerifier(env.Issuer.JoinPath().String(), keys, &oidc.Config{ClientID: audience, SupportedSigningAlgs: cfg.Algorithms}), keys, nil
}

func readService(ctx context.Context, url string, out any) error {
	if !strings.HasPrefix(url, "https://") {
		return errLogin
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "libhttpclient/1.0.0.0")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Scheme != "https" {
		return errLogin
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func fetchKeys(ctx context.Context, url string) (jose.JSONWebKeySet, error) {
	var raw struct{ Keys []map[string]any }
	var set jose.JSONWebKeySet
	if err := readService(ctx, url, &raw); err != nil {
		return set, err
	}
	if len(raw.Keys) == 0 || len(raw.Keys) > 128 {
		return set, errLogin
	}
	for _, key := range raw.Keys {
		// Minecraft encodes some x5t thumbprints in hex instead of base64url.
		if thumb, _ := key["x5t"].(string); len(thumb) == 40 {
			b, err := hex.DecodeString(thumb)
			if err != nil {
				return set, err
			}
			key["x5t"] = base64.RawURLEncoding.EncodeToString(b)
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return set, err
	}
	err = json.Unmarshal(b, &set)
	return set, err
}

func (s *signingKeys) refresh(ctx context.Context) error {
	s.mu.Lock()
	if s.loading == nil {
		if time.Now().Before(s.next) {
			s.mu.Unlock()
			return errLogin
		}
		s.loading = &keyRefresh{done: make(chan struct{})}
		s.wake <- struct{}{}
	}
	f := s.loading
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stopped:
		return context.Canceled
	case <-f.done:
		return f.err
	}
}

func (s *signingKeys) matching(id string) []jose.JSONWebKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		return s.keys.Keys
	}
	return s.keys.Key(id)
}

func (s *signingKeys) VerifySignature(ctx context.Context, token string) ([]byte, error) {
	signed, err := jose.ParseSignedCompact(token, s.algorithms)
	if err != nil {
		return nil, err
	}
	id := signed.Signatures[0].Header.KeyID
	keys := s.matching(id)
	if len(keys) == 0 && id != "" {
		if err = s.refresh(ctx); err != nil {
			return nil, err
		}
		keys = s.matching(id)
	}
	for _, key := range keys {
		if data, err := signed.Verify(&key); err == nil {
			return data, nil
		}
	}
	return nil, errLogin
}

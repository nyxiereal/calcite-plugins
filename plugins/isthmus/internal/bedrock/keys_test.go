package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestSigningKeyRotation(t *testing.T) {
	a, b := testKey(t), testKey(t)
	old := jose.JSONWebKey{Key: a, KeyID: "old"}
	next := jose.JSONWebKey{Key: b, KeyID: "new"}
	signed := func(k jose.JSONWebKey) string { return sign(t, k, jose.ES384, map[string]any{"sub": "test"}) }
	token, rotated := signed(old), signed(next)
	synctest.Test(t, func(t *testing.T) {
		original := http.DefaultClient
		defer func() { http.DefaultClient = original }()
		current := old
		var calls atomic.Int32
		discovery := 0
		down := false
		http.DefaultClient = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			if down {
				return nil, io.EOF
			}
			data, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{current.Public()}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), Request: req}, err
		})}
		var auth authenticator
		keys := &signingKeys{url: "https://issuer.invalid/keys", algorithms: []jose.SignatureAlgorithm{jose.ES384}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go auth.maintain(ctx, func(ctx context.Context) (*oidc.IDTokenVerifier, *signingKeys, error) {
			discovery++
			if discovery < 3 {
				return nil, nil, io.EOF
			}
			return oidc.NewVerifier("issuer", keys, &oidc.Config{ClientID: audience}), keys, nil
		})
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if auth.verifier.Load() == nil || discovery != 3 {
			t.Fatal("discovery did not recover", discovery)
		}
		check := func(token string, want bool) {
			t.Helper()
			if _, err := keys.VerifySignature(ctx, token); (err == nil) != want {
				t.Fatalf("valid=%v, expected %v, %v", err == nil, want, err)
			}
		}
		check(token, true)
		current = next
		check(rotated, false)
		if calls.Load() != 1 {
			t.Fatal("miss retried too soon")
		}
		time.Sleep(time.Minute)
		down = true
		for range 20 {
			check(rotated, false)
		}
		check(token, true)
		if calls.Load() != 2 {
			t.Fatal("failed key fetch retried", calls.Load())
		}
		down = false
		time.Sleep(time.Minute)
		check(rotated, true)
		check(token, false)
		keys.mu.Lock()
		current = old
		keys.mu.Unlock()
		time.Sleep(time.Hour - 2*time.Minute)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal("hourly refresh ignored the last successful fetch")
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		check(token, true)
		check(rotated, false)
		if calls.Load() != 4 {
			t.Fatal("expected hourly refresh", calls.Load())
		}
	})
}

func TestRefreshOutlivesWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original := http.DefaultClient
		defer func() { http.DefaultClient = original }()
		started, release := make(chan struct{}), make(chan struct{})
		http.DefaultClient = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			close(started)
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-release:
				return nil, io.ErrUnexpectedEOF
			}
		})}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s := &signingKeys{url: "https://issuer.invalid/keys", last: time.Now(), wake: make(chan struct{}, 1), stopped: make(chan struct{})}
		go s.run(ctx)
		client, cancel := context.WithCancel(ctx)
		first := make(chan error, 1)
		go func() { first <- s.refresh(client) }()
		<-started
		cancel()
		if !errors.Is(<-first, context.Canceled) {
			t.Fatal("client still waiting")
		}
		others := make(chan error, 2)
		for range 2 {
			go func() { others <- s.refresh(ctx) }()
		}
		synctest.Wait()
		close(release)
		for range 2 {
			if err := <-others; !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal("lost shared error", err)
			}
		}
	})
}

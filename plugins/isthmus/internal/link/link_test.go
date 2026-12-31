package link

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const account = `{"bedrock_id":42,"java_id":"2a40d776-1dbc-4457-a3ee-763c4289b8a2","java_name":"Test_42","last_name_update":0}`

func standIn(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:27208")
	if err != nil {
		t.Fatal(err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: handler}}
	s.Start()
	t.Cleanup(s.Close)
	return s.URL + "/v2/link/bedrock/"
}

func TestLinkLifecycle(t *testing.T) {
	var calls atomic.Int32
	server := standIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/link/bedrock/42" {
			t.Errorf("wrong path %s", r.URL.Path)
		}
		switch calls.Add(1) {
		case 1, 4:
			w.WriteHeader(503)
		case 2, 5:
			io.WriteString(w, "{}")
		case 3:
			io.WriteString(w, account)
		default:
			w.WriteHeader(429)
		}
	})
	o := Options{CacheFile: filepath.Join(t.TempDir(), "state", "global.json")}
	open := func() *Resolver {
		r, err := New(o)
		if err != nil {
			t.Fatal(err)
		}
		r.base = server
		return r
	}
	r := open()
	check := func(state State, count int32) {
		t.Helper()
		got := r.Lookup(t.Context(), 42)
		if got.State != state || calls.Load() != count {
			t.Fatalf("%+v after %d calls, want %d after %d", got, calls.Load(), state, count)
		}
		if state == Linked && (got.Name != "Test_42" || got.UUID.String() != "2a40d776-1dbc-4457-a3ee-763c4289b8a2") {
			t.Fatal(got)
		}
	}
	check(Unknown, 1)
	check(NotLinked, 2)
	check(NotLinked, 2)
	r.cache[42] = entry{Result: Result{State: NotLinked}, checked: time.Now().Add(-61 * time.Second)}
	check(Linked, 3)
	check(Linked, 3)
	r = open()
	check(Linked, 4)
	check(NotLinked, 5)
	r = open()
	check(NotLinked, 6)
}

func TestLookupFailures(t *testing.T) {
	var body atomic.Value
	server := standIn(t, func(w http.ResponseWriter, r *http.Request) {
		b := body.Load().(string)
		switch b {
		case "timeout":
			<-r.Context().Done()
		case "redirect":
			http.Redirect(w, r, "/different", 302)
		case "missing":
			w.WriteHeader(404)
		default:
			io.WriteString(w, b)
		}
	})
	r, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	r.base = server
	for _, s := range []string{"null", "", `{"message":"no"}`, "redirect", "missing", strings.Repeat(" ", 4096) + "{}", strings.Replace(account, "42", "43", 1), strings.Replace(account, "Test_42", ".Bad", 1), strings.Replace(account, "2a40d776", "notuuid", 1), "timeout"} {
		body.Store(s)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		v := r.Lookup(ctx, 42)
		cancel()
		if v.State != Unknown || len(r.cache) != 0 {
			t.Errorf("%q incorrectly cached", s)
		}
	}
}

func TestLocalFirst(t *testing.T) {
	file := filepath.Join(t.TempDir(), "links.json")
	write := func(data string) {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("[" + account + "]")
	for _, disabled := range []bool{false, true} {
		r, err := New(Options{LocalFile: file, DisableGlobal: disabled})
		if err != nil {
			t.Fatal(err)
		}
		r.base = "invalid"
		if v := r.Lookup(t.Context(), 42); v.State != Linked || v.Name != "Test_42" {
			t.Fatal(v)
		}
		if got := r.Lookup(t.Context(), 43); (got.State == NotLinked) != disabled {
			t.Fatal(got)
		}
	}
	for _, bad := range []string{"null", "[" + account + "," + account + "]", "[{}]"} {
		write(bad)
		if _, err := New(Options{LocalFile: file}); err == nil {
			t.Fatal("accepted invalid links")
		}
	}
}

func TestCacheAge(t *testing.T) {
	for _, state := range []State{Linked, NotLinked} {
		path := filepath.Join(t.TempDir(), "cache.json")
		r, err := New(Options{CacheFile: path})
		if err != nil {
			t.Fatal(err)
		}
		result := Result{State: NotLinked}
		if state == Linked {
			result = record{42, "2a40d776-1dbc-4457-a3ee-763c4289b8a2", "Test_42"}.result()
		}
		for _, age := range []time.Duration{maxAge - time.Hour, maxAge + time.Hour} {
			r.cache[42] = entry{Result: result, checked: time.Now().Add(-age)}
			if err = r.save(); err != nil {
				t.Fatal(err)
			}
			after, err := New(r.options)
			if err != nil {
				t.Fatal(err)
			}
			after.base = "invalid"
			want := state
			if age > maxAge {
				want = Unknown
			}
			if got := after.Lookup(t.Context(), 42); got.State != want {
				t.Fatal(age, want, got)
			}
		}
	}
}

func TestReloadLocalLinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "links.json")
	write := func(data string) {
		if err := os.WriteFile(path+".tmp", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	write("[]")
	r, err := New(Options{LocalFile: path, DisableGlobal: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, data := range []string{"[" + account + "]", "broken", "[]"} {
		write(data)
		if got := r.Lookup(t.Context(), 42); (got.State == Linked) != (i != 2) {
			t.Fatal(i, got)
		}
	}
}

func TestDamagedCacheAndSaveFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{CacheFile: path})
	if err != nil || len(r.cache) != 0 {
		t.Fatal("damaged cache prevented login", err)
	}
	r.options.CacheFile = filepath.Join(path, "no-directory")
	r.base = standIn(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, account) })
	if got := r.Lookup(t.Context(), 42); got.State != Linked || r.cache[42].State != Linked {
		t.Fatal("lost confirmed answer after save failure", got)
	}
}

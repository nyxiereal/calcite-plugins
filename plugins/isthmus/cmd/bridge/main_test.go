package main

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type slowPlayer struct {
	reason string
	closed bool
}

func (p *slowPlayer) Disconnect(reason string) error {
	p.reason = reason
	time.Sleep(2 * time.Second)
	return p.Close()
}

func (p *slowPlayer) Close() error {
	p.closed = true
	return nil
}

func TestFullServerDoesNotBlockAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var players sync.WaitGroup
		slots := make(chan struct{}, 2)
		var a, b, overflow slowPlayer
		start := time.Now()
		for _, p := range []*slowPlayer{&a, &b, &overflow} {
			refuse(&players, slots, p)
		}
		if time.Since(start) != 0 || len(slots) != cap(slots) {
			t.Fatal("admission waited for a slow disconnect")
		}
		players.Wait()
		if a.reason == "" || b.reason == "" {
			t.Fatal("skipped the refusal message")
		}
		if !overflow.closed || overflow.reason != "" {
			t.Fatal("excess client did not close immediately")
		}
		if !a.closed || !b.closed || len(slots) != 0 {
			t.Fatal("shutdown left a refusal in progress")
		}
	})
}

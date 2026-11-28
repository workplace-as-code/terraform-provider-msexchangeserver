package client

import (
	"context"
	"testing"
	"time"
)

// shortWaits replaces NotFoundWaits with n pauses of a millisecond for one test.
func shortWaits(t *testing.T, n int) {
	t.Helper()
	saved := NotFoundWaits
	NotFoundWaits = make([]time.Duration, n)
	for i := range NotFoundWaits {
		NotFoundWaits[i] = time.Millisecond
	}
	t.Cleanup(func() { NotFoundWaits = saved })
}

// TestWaitUntilFound: an object created on another domain controller is found
// after a few reads; a missing one is read once per pause, plus the first read.
func TestWaitUntilFound(t *testing.T) {
	shortWaits(t, 5)

	reads := 0
	if !WaitUntilFound(context.Background(), func() bool { reads++; return reads == 3 }) {
		t.Fatal("not found, want found on the third read")
	}
	if reads != 3 {
		t.Errorf("%d reads, want 3", reads)
	}

	reads = 0
	if WaitUntilFound(context.Background(), func() bool { reads++; return false }) {
		t.Fatal("found, want not found")
	}
	if reads != len(NotFoundWaits)+1 {
		t.Errorf("%d reads, want %d", reads, len(NotFoundWaits)+1)
	}
}

// TestWaitUntilFoundStopsOnCancel: a cancelled run (Ctrl+C, timeout) stops waiting.
func TestWaitUntilFoundStopsOnCancel(t *testing.T) {
	saved := NotFoundWaits
	NotFoundWaits = []time.Duration{time.Hour}
	t.Cleanup(func() { NotFoundWaits = saved })

	ctx, cancel := context.WithCancel(context.Background())
	reads := 0
	done := make(chan bool)
	go func() { done <- WaitUntilFound(ctx, func() bool { reads++; return false }) }()
	cancel()
	select {
	case found := <-done:
		if found || reads != 1 {
			t.Errorf("found=%v after %d reads, want false after 1", found, reads)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after the context was cancelled")
	}
}

// TestNotFoundWaitsCoverTheLabLag: about 30 s in all, twice the 15 s after
// which a role group was still not found on the second domain controller of
// the lab (the lag itself is unknown).
func TestNotFoundWaitsCoverTheLabLag(t *testing.T) {
	var total time.Duration
	for _, w := range NotFoundWaits {
		total += w
	}
	if total < 20*time.Second || total > 40*time.Second {
		t.Errorf("waits total %s, want about 30s", total)
	}
}

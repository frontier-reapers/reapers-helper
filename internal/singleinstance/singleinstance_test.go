package singleinstance

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func uniqueTestAppID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("reapers-helper-test-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func TestAcquireFocusAndReacquire(t *testing.T) {
	appID := uniqueTestAppID(t)

	var firstFocusCalls atomic.Int32
	firstDone := make(chan struct{}, 4)
	lock, err := Acquire(appID, func() {
		firstFocusCalls.Add(1)
		firstDone <- struct{}{}
	})
	if err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}
	defer func() { _ = lock.Close() }()

	// Second launch fails with ErrAlreadyRunning and triggers onFocus on first instance.
	second, err := Acquire(appID, nil)
	if !errors.Is(err, ErrAlreadyRunning) || second != nil {
		t.Fatalf("second Acquire = (%v, %v), want (nil, ErrAlreadyRunning)", second, err)
	}
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first focus callback")
	}

	// SetOnFocus replaces the callback cleanly; third launch triggers the new callback.
	secondCh := make(chan struct{}, 2)
	lock.SetOnFocus(func() {
		secondCh <- struct{}{}
	})
	third, err := Acquire(appID, nil)
	if !errors.Is(err, ErrAlreadyRunning) || third != nil {
		t.Fatalf("third Acquire = (%v, %v), want (nil, ErrAlreadyRunning)", third, err)
	}
	select {
	case <-secondCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for replaced focus callback")
	}
	if firstFocusCalls.Load() != 1 {
		t.Fatalf("first focus callback count = %d, want 1", firstFocusCalls.Load())
	}

	// Closing the primary lock allows a new instance to acquire cleanly.
	if err := lock.Close(); err != nil {
		t.Fatalf("lock.Close failed: %v", err)
	}
	reacquired, err := Acquire(appID, nil)
	if err != nil {
		t.Fatalf("re-acquire after Close failed: %v", err)
	}
	_ = reacquired.Close()
}

func TestConcurrentAcquireAllowsOnlyOnePrimary(t *testing.T) {
	appID := uniqueTestAppID(t)
	const workers = 5

	var wg sync.WaitGroup
	var mu sync.Mutex
	var wins []*Lock
	var alreadyCount int
	var otherErrs []error

	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			l, err := Acquire(appID, nil)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && l != nil:
				wins = append(wins, l)
			case errors.Is(err, ErrAlreadyRunning):
				alreadyCount++
			default:
				otherErrs = append(otherErrs, err)
			}
		}()
	}

	close(start)
	wg.Wait()

	for _, l := range wins {
		_ = l.Close()
	}

	if len(otherErrs) > 0 {
		t.Fatalf("unexpected errors during concurrent Acquire: %v", otherErrs)
	}
	if len(wins) != 1 || alreadyCount != workers-1 {
		t.Fatalf("wins=%d alreadyCount=%d, want 1 and %d", len(wins), alreadyCount, workers-1)
	}
}

func TestAcquireWithLongAppID(t *testing.T) {
	longID := fmt.Sprintf("%s-very-long-application-identifier-exceeding-unix-sun-path-limits-across-platforms-%d", uniqueTestAppID(t), time.Now().UnixNano())
	if len(longID) <= 80 {
		t.Fatalf("expected longID > 80 chars, got %d", len(longID))
	}

	lock, err := Acquire(longID, nil)
	if err != nil {
		t.Fatalf("Acquire with long appID failed: %v", err)
	}
	defer func() { _ = lock.Close() }()

	if second, err := Acquire(longID, nil); !errors.Is(err, ErrAlreadyRunning) || second != nil {
		t.Fatalf("duplicate Acquire with long appID = (%v, %v), want (nil, ErrAlreadyRunning)", second, err)
	}
}

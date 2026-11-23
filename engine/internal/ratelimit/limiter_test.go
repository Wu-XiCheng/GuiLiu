package ratelimit

import (
	"context"
	"testing"
	"time"
)

func TestUnlimitedNeverWaits(t *testing.T) {
	l := New()
	start := time.Now()
	for i := 0; i < 100; i++ {
		if err := l.Wait(context.Background(), 64*1024); err != nil {
			t.Fatalf("wait: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("unlimited limiter delayed %v", elapsed)
	}
}

func TestWaitPacesAtConfiguredRate(t *testing.T) {
	const rate = 200 * 1024 // 200 KiB/s
	l := New()
	l.SetBytesPerSec(rate)

	start := time.Now()
	for i := 0; i < 10; i++ {
		if err := l.Wait(context.Background(), 20*1024); err != nil {
			t.Fatalf("wait: %v", err)
		}
	}
	elapsed := time.Since(start)

	// 200 KiB at 200 KiB/s should take about one second. The first burst is
	// free, so allow a generous lower bound but insist the wait is real.
	if elapsed < 600*time.Millisecond {
		t.Fatalf("paced %v for 200 KiB at %d B/s, expected about 1s", elapsed, rate)
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("overshot: %v", elapsed)
	}
}

func TestWaitHonoursContext(t *testing.T) {
	l := New()
	l.SetBytesPerSec(1024) // 1 KiB/s: a 64 KiB read must wait a long time

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := l.Wait(ctx, 64*1024)
	if err == nil {
		t.Fatal("expected a context error")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("context cancel was ignored for %v", elapsed)
	}
}

func TestSetRateClearsBudget(t *testing.T) {
	l := New()
	l.SetBytesPerSec(1024 * 1024)
	if err := l.Wait(context.Background(), 600*1024); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got := l.BytesPerSec(); got != 1024*1024 {
		t.Fatalf("BytesPerSec = %d", got)
	}

	l.SetBytesPerSec(0)
	start := time.Now()
	if err := l.Wait(context.Background(), 10*1024*1024); err != nil {
		t.Fatalf("wait after disable: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("disabled limiter still delayed %v", elapsed)
	}
	if got := l.BytesPerSec(); got != 0 {
		t.Fatalf("BytesPerSec after disable = %d", got)
	}
}

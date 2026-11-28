package config

import (
	"testing"
	"time"
)

func TestQueueWindowAcrossMidnight(t *testing.T) {
	window := QueueWindow{Start: "22:00", End: "07:00"}
	for value, expected := range map[string]bool{"21:59": false, "22:00": true, "00:00": true, "06:59": true, "07:00": false} {
		now, err := time.Parse("15:04", value)
		if err != nil || !window.Valid() || window.Allows(now) != expected {
			t.Fatalf("window at %s: want %t, got %t", value, expected, window.Allows(now))
		}
	}
	if (QueueWindow{Start: "12:00", End: "12:00"}).Valid() || (QueueWindow{Start: "22:00"}).Valid() {
		t.Fatal("invalid queue window was accepted")
	}
}

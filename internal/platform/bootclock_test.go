package platform

import (
	"testing"
	"time"
)

func TestBootElapsedAdvances(t *testing.T) {
	a := BootElapsed()
	time.Sleep(50 * time.Millisecond)
	b := BootElapsed()
	if a < 0 || b-a < 25*time.Millisecond {
		t.Fatalf("BootElapsed did not advance: %v then %v", a, b)
	}
}

func TestBootElapsedNeverGoesBackwards(t *testing.T) {
	prev := BootElapsed()
	for range 10000 {
		now := BootElapsed()
		if now < prev {
			t.Fatalf("BootElapsed went backwards: %v then %v", prev, now)
		}
		prev = now
	}
}

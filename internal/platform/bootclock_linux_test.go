//go:build linux

package platform

import (
	"testing"
	"time"
)

func TestBootElapsedCountsFromBoot(t *testing.T) {
	if got, up := BootElapsed(), time.Since(processStart); got < up {
		t.Fatalf("BootElapsed is %v, less than the process uptime %v", got, up)
	}
}

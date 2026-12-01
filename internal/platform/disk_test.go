package platform

import "testing"

func TestFreeDiskBytes(t *testing.T) {
	free, err := FreeDiskBytes(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if free == 0 {
		t.Fatal("want some free space in the temp dir")
	}
	if _, err := FreeDiskBytes("/definitely/not/here/netscan"); err == nil {
		t.Fatal("want an error for a missing path")
	}
}

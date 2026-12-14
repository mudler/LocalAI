package reclaim

import (
	"math"
	"testing"
)

func TestFsBytesUsesTheFragmentSize(t *testing.T) {
	// A file system whose preferred I/O size is 1 MiB but whose counts are in
	// 4 KiB fragments: the counts must not be scaled by the I/O size.
	free, total, err := fsBytes(1<<20, 4096, 1000, 400)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1000*4096 || free != 400*4096 {
		t.Fatalf("got free=%d total=%d, want %d and %d", free, total, 400*4096, 1000*4096)
	}
}

func TestFsBytesFallsBackToTheBlockSize(t *testing.T) {
	free, total, err := fsBytes(4096, 0, 10, 5)
	if err != nil || total != 40960 || free != 20480 {
		t.Fatalf("got free=%d total=%d err=%v", free, total, err)
	}
}

func TestFsBytesRefusesNoUnitAndOverflow(t *testing.T) {
	if _, _, err := fsBytes(0, 0, 10, 5); err == nil {
		t.Fatal("no block size must be an error")
	}
	if _, _, err := fsBytes(4096, 4096, math.MaxUint64, 0); err == nil {
		t.Fatal("a count that overflows must be an error")
	}
}

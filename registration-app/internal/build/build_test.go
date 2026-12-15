package build

import (
	"testing"
	"time"
)

func TestCurrentDevBuild(t *testing.T) {
	commit, stamped = "", ""
	got := Current()
	if got.Commit != "" || got.Dirty || !got.Time.IsZero() {
		t.Fatalf("dev build: got %+v", got)
	}
}

func TestCurrentStamped(t *testing.T) {
	commit, stamped = "abc123-dirty", "2026-12-15T11:56:02Z"
	t.Cleanup(func() { commit, stamped = "", "" })
	got := Current()
	if got.Commit != "abc123" || !got.Dirty {
		t.Fatalf("commit/dirty: got %+v", got)
	}
	want := time.Date(2026, 12, 15, 11, 56, 2, 0, time.UTC)
	if !got.Time.Equal(want) || got.Time.Location() != time.UTC {
		t.Fatalf("time: got %v want %v", got.Time, want)
	}
}

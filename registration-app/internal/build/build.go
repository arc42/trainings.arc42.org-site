// Package build tells the service which commit it runs, so the admin app's
// System page can show it without anyone opening fly or GitHub Actions.
package build

import (
	"strings"
	"time"
)

// Stamped at link time (-ldflags "-X ...") by the Dockerfile, from build args
// that the deploy workflow and `make reg-deploy` pass in. They cannot come from
// runtime/debug.ReadBuildInfo: fly builds with registration-app/ as the
// context, so there is no .git for Go to read the revision from.
//
// Empty in `go run` and in tests, which callers show as a development build
// rather than as a missing value.
var (
	commit  string // full SHA, "-dirty" appended for an uncommitted tree
	stamped string // RFC 3339, UTC
)

// Info is the build the running binary came from.
type Info struct {
	Commit string    // full SHA without the dirty suffix; empty for a dev build
	Dirty  bool      // built from a tree with uncommitted changes
	Time   time.Time // zero if unstamped or unparseable
}

// Current returns the stamped build information.
func Current() Info {
	c, dirty := strings.CutSuffix(commit, "-dirty")
	info := Info{Commit: c, Dirty: dirty}
	if t, err := time.Parse(time.RFC3339, stamped); err == nil {
		info.Time = t.UTC()
	}
	return info
}

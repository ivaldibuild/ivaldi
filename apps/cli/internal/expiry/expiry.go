// Package expiry reads the --expires-at and --expires-in flags that say when
// something ivaldictl creates, such as an API token or a grant, stops
// working.
package expiry

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Flags holds --expires-at and --expires-in.
type Flags struct {
	at, in string
}

// Register adds the flags to cmd, saying what stops when it expires, such as
// "it stops working".
func (f *Flags) Register(cmd *cobra.Command, what string) {
	fl := cmd.Flags()
	fl.StringVar(&f.at, "expires-at", "", "When "+what+", as RFC 3339, such as 2027-06-01T00:00:00Z")
	fl.StringVar(&f.in, "expires-in", "", "How long until "+what+", such as 90d or 12h")
	cmd.MarkFlagsMutuallyExclusive("expires-at", "expires-in")
}

// Time returns when it expires, counting --expires-in from now, or nil for
// never.
func (f Flags) Time(now time.Time) (*time.Time, error) {
	switch {
	case f.at != "":
		t, err := time.Parse(time.RFC3339, f.at)
		if err != nil {
			return nil, fmt.Errorf("--expires-at %q must be RFC 3339, such as 2027-06-01T00:00:00Z", f.at)
		}
		return &t, nil
	case f.in != "":
		d, err := parseDuration(f.in)
		if err != nil {
			return nil, err
		}
		t := now.Add(d).UTC().Truncate(time.Second)
		return &t, nil
	}
	return nil, nil
}

// parseDuration reads a whole number of days, such as 90d, or a Go
// duration, such as 12h.
func parseDuration(s string) (time.Duration, error) {
	invalid := fmt.Errorf("--expires-in %q must be days, such as 90d, or a duration, such as 12h", s)
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, invalid
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, invalid
		}
	}
	if d <= 0 {
		return 0, errors.New("--expires-in must be in the future")
	}
	return d, nil
}

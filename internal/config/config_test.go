package config

import (
	"testing"
	"time"
)

func TestLegacyCron(t *testing.T) {
	for _, tc := range []struct{ spec, want string }{
		{"0 12 * * 0", "2026-01-05"}, {"0 12 * * 6", "2026-01-04"}, {"0 12 5 * mon", "2026-01-05"}, {"0 12 * * 0-4", "2026-01-02"},
	} {
		s, err := Schedule(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Next(time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC)).Format("2006-01-02"); got != tc.want {
			t.Errorf("%s: got %s", tc.spec, got)
		}
	}
}

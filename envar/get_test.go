package envar

import (
	"testing"
	"time"
)

/**
* TestGetDuration: checks values with unit, without unit (seconds), empty and invalid
* @param t *testing.T
**/
func TestGetDuration(t *testing.T) {
	const def = 7 * time.Minute
	cases := map[string]time.Duration{
		"":       def,
		"30s":    30 * time.Second,
		"1h30m":  90 * time.Minute,
		"250ms":  250 * time.Millisecond,
		"30":     30 * time.Second,
		"1.5":    1500 * time.Millisecond,
		"0":      0,
		" 10s ":  10 * time.Second,
		"abc":    def,
		"5 days": def,
		"NaN":    def,
		"1e30":   def,
	}

	for value, want := range cases {
		SetStr("ENVAR_TEST_DURATION", value)
		if got := GetDuration("ENVAR_TEST_DURATION", def); got != want {
			t.Errorf("GetDuration with %q = %s, want %s", value, got, want)
		}
	}

	if got := GetDuration("ENVAR_TEST_UNSET", def); got != def {
		t.Errorf("GetDuration unset = %s, want %s", got, def)
	}
}

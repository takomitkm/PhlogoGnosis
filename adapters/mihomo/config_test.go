package mihomo

import (
	"math"
	"testing"
)

// validConfig returns a Config that passes Validate() with the default
// SwitchMargin. DefaultConfig leaves the business-required live_group empty on
// purpose, so this fills it in; every decision threshold keeps its default.
func validConfig() Config {
	cfg := DefaultConfig()
	cfg.LiveGroup = "live" // differs from MeasureGroup "__phlogo_measure"
	return cfg
}

// TestSwitchMarginValidateDirect calls Config.Validate() directly on
// directly-constructed configs (not through Agent.New), so the adapter config
// boundary itself is covered. NaN bypasses a bare `<0 || >1` range check;
// ±Inf are excluded by the range. 0 and 1 are legal endpoints.
func TestSwitchMarginValidateDirect(t *testing.T) {
	rejected := []struct {
		name string
		v    float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
		{"negative", -0.01},
		{"above one", 1.5},
	}
	for _, tc := range rejected {
		cfg := validConfig()
		cfg.SwitchMargin = tc.v
		if err := cfg.Validate(); err == nil {
			t.Fatalf("switch_margin %s (%v) accepted", tc.name, tc.v)
		}
	}
	accepted := []struct {
		name string
		v    float64
	}{
		{"zero", 0},
		{"one", 1},
		{"typical default", 0.15},
		{"small finite", math.SmallestNonzeroFloat64},
	}
	for _, tc := range accepted {
		cfg := validConfig()
		cfg.SwitchMargin = tc.v
		if err := cfg.Validate(); err != nil {
			t.Fatalf("switch_margin %s (%v) rejected: %v", tc.name, tc.v, err)
		}
	}
}

// TestValidConfigBaselinePasses documents that DefaultConfig needs live_group
// and then validates at the default SwitchMargin; the base every boundary case
// mutates is itself valid.
func TestValidConfigBaselinePasses(t *testing.T) {
	if err := validConfig().Validate(); err != nil {
		t.Fatalf("baseline valid config must pass Validate(): %v", err)
	}
	if got := validConfig().SwitchMargin; got != 0.15 {
		t.Fatalf("baseline switch_margin = %v, want the safe default 0.15", got)
	}
}

package config

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsAndLoad(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"storage":{"path":"x.json"},"scheduler":{"global_limit":2,"per_node_limit":1},"measurement":{"timeout_seconds":3},"selection":{"confirmations":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Storage.Path != "x.json" || loaded.Scheduler.GlobalLimit != 2 || loaded.Selection.Confirmations != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestInvalidConfigRejected(t *testing.T) {
	cfg := Default()
	cfg.Scheduler.GlobalLimit = 0
	if err := cfg.Validate(); err == nil {
		t.Fatalf("invalid scheduler limit must fail")
	}
}

func TestSecurityPolicyFromConfig(t *testing.T) {
	cfg := Default()
	if cfg.Security.Policy().AllowLoopback {
		t.Fatal("loopback must be denied by default")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"storage":{"path":"x.json"},"security":{"allow_loopback":true,"allowed_hosts":[".example.com"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := loaded.Security.Policy()
	if !p.AllowLoopback || len(p.AllowedHosts) != 1 {
		t.Fatalf("policy = %+v", p)
	}
	if len(p.DeniedCIDRs) == 0 {
		t.Fatal("default metadata CIDRs must survive a partial security block")
	}
}

func TestInvalidBudgetAndDecisionRejected(t *testing.T) {
	cfg := Default()
	cfg.Budget.DayBytes = -1
	if err := cfg.Validate(); err == nil {
		t.Fatal("negative budget must fail")
	}
	cfg = Default()
	cfg.Decision.SwitchMargin = 1.5
	if err := cfg.Validate(); err == nil {
		t.Fatal("out-of-range switch margin must fail")
	}
	cfg = Default()
	cfg.Scheduler.HeavyLimit = cfg.Scheduler.GlobalLimit + 1
	if err := cfg.Validate(); err == nil {
		t.Fatal("heavy limit above global must fail")
	}
}

func TestPowerConfigValidationAndDefaultOff(t *testing.T) {
	cfg := Default()
	if cfg.Power.Enabled {
		t.Fatal("power profile must be disabled by default")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default power config must validate: %v", err)
	}
	cfg.Power.Enabled = true
	cfg.Power.CriticalBatteryPercent = cfg.Power.LowBatteryPercent + 1
	if err := cfg.Validate(); err == nil {
		t.Fatal("critical battery above low threshold must fail")
	}
	cfg = Default()
	cfg.Power.Enabled = true
	cfg.Power.Confirmations = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("enabled power profile requires at least one confirmation")
	}
	cfg = Default()
	cfg.Power.Enabled = true
	cfg.Power.MaxAgeSeconds = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("enabled power profile requires a positive max age")
	}
}
func TestDecisionThresholdsRejectNaNAndInfinity(t *testing.T) {
	// Directly constructed Config (bypassing JSON decoding) must be validated
	// completely: NaN slips past `<0 || >1` because every comparison against
	// NaN is false, so it needs an explicit IsNaN guard.
	invalid := []struct {
		name  string
		field func(*DecisionConfig)
	}{
		{"min_confidence NaN", func(d *DecisionConfig) { d.MinConfidence = math.NaN() }},
		{"min_confidence +Inf", func(d *DecisionConfig) { d.MinConfidence = math.Inf(1) }},
		{"min_confidence -Inf", func(d *DecisionConfig) { d.MinConfidence = math.Inf(-1) }},
		{"switch_margin NaN", func(d *DecisionConfig) { d.SwitchMargin = math.NaN() }},
		{"switch_margin +Inf", func(d *DecisionConfig) { d.SwitchMargin = math.Inf(1) }},
		{"switch_margin -Inf", func(d *DecisionConfig) { d.SwitchMargin = math.Inf(-1) }},
		{"both NaN", func(d *DecisionConfig) { d.MinConfidence = math.NaN(); d.SwitchMargin = math.NaN() }},
	}
	for _, tc := range invalid {
		cfg := Default()
		tc.field(&cfg.Decision)
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
}

func TestDecisionThresholdsFiniteBoundaries(t *testing.T) {
	valid := []struct {
		name   string
		minC   float64
		margin float64
	}{
		{"both zero", 0, 0},
		{"both one", 1, 1},
		{"typical", 0.3, 0.15},
		{"min_confidence zero, margin one", 0, 1},
		{"min_confidence one, margin zero", 1, 0},
		{"smallest finite", math.SmallestNonzeroFloat64, math.SmallestNonzeroFloat64},
	}
	for _, tc := range valid {
		cfg := Default()
		cfg.Decision.MinConfidence = tc.minC
		cfg.Decision.SwitchMargin = tc.margin
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%s rejected: %v", tc.name, err)
		}
	}
	// Default configuration still validates.
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() must validate: %v", err)
	}
}

func TestDecisionThresholdsRejectOutOfRangeFinite(t *testing.T) {
	// Existing range contract preserved for finite values.
	invalid := []struct {
		name   string
		minC   float64
		margin float64
	}{
		{"min_confidence negative", -0.01, 0.15},
		{"min_confidence above one", 1.01, 0.15},
		{"switch_margin negative", 0.3, -0.01},
		{"switch_margin above one", 0.3, 1.5},
	}
	for _, tc := range invalid {
		cfg := Default()
		cfg.Decision.MinConfidence = tc.minC
		cfg.Decision.SwitchMargin = tc.margin
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
}

func TestLegacySelectionThresholdsRejectNonFinite(t *testing.T) {
	// config.SelectionConfig is the legacy node-era block. Its float thresholds
	// (MinScore, SwitchMargin) are an absolute score difference, not a [0,1]
	// relative gain, so only non-finite values are rejected; arbitrary finite
	// values keep their meaning. Tests construct Config directly and call
	// Validate().
	rejected := []struct {
		name   string
		mutate func(*Config)
	}{
		{"switch_margin NaN", func(c *Config) { c.Selection.SwitchMargin = math.NaN() }},
		{"switch_margin +Inf", func(c *Config) { c.Selection.SwitchMargin = math.Inf(1) }},
		{"switch_margin -Inf", func(c *Config) { c.Selection.SwitchMargin = math.Inf(-1) }},
		{"min_score NaN", func(c *Config) { c.Selection.MinScore = math.NaN() }},
		{"min_score +Inf", func(c *Config) { c.Selection.MinScore = math.Inf(1) }},
		{"min_score -Inf", func(c *Config) { c.Selection.MinScore = math.Inf(-1) }},
	}
	for _, tc := range rejected {
		cfg := Default()
		tc.mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	accepted := []struct {
		name   string
		mutate func(*Config)
	}{
		{"zero margin", func(c *Config) { c.Selection.SwitchMargin = 0 }},
		{"default margin", func(c *Config) { c.Selection.SwitchMargin = 0.05 }},
		{"large finite margin (absolute units)", func(c *Config) { c.Selection.SwitchMargin = 12.5 }},
		{"negative finite margin", func(c *Config) { c.Selection.SwitchMargin = -1 }},
		{"negative finite min score", func(c *Config) { c.Selection.MinScore = -0.5 }},
	}
	for _, tc := range accepted {
		cfg := Default()
		tc.mutate(&cfg)
		if err := cfg.Validate(); err != nil {
			t.Fatalf("%s rejected: %v", tc.name, err)
		}
	}
	// Default() still validates with its legacy selection defaults.
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() must validate: %v", err)
	}
}

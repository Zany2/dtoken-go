package config

import "testing"

// TestDynamicActivityConfiguration verifies opt-in and clone independence. TestDynamicActivityConfiguration 验证显式开启和克隆独立性。
func TestDynamicActivityConfiguration(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DynamicActiveTimeout {
		t.Fatal("dynamic activity must default off")
	}
	if cfg.SetDynamicActiveTimeout(true) != cfg {
		t.Fatal("setter lost chaining")
	}
	clone := cfg.Clone()
	cfg.SetDynamicActiveTimeout(false)
	if !clone.DynamicActiveTimeout || cfg.DynamicActiveTimeout {
		t.Fatal("clone policy mismatch")
	}
	if err := clone.Validate(); err != nil {
		t.Fatal(err)
	}
}

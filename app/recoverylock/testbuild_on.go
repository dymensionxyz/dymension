//go:build recoverylock_test

package recoverylock

import "testing"

var testOverride *Config

func testConfig() *Config {
	if testing.Testing() {
		return testOverride
	}
	return nil
}

// SetTestConfig validates and installs an in-memory manifest for a single test.
func SetTestConfig(t *testing.T, raw, list []byte) {
	t.Helper()
	cfg, err := parseManifest(raw, list, true)
	if err != nil {
		t.Fatal(err)
	}
	prior := testOverride
	testOverride = cfg
	t.Cleanup(func() { testOverride = prior })
}

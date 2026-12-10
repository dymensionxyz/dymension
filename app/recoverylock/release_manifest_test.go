//go:build recoverylock_release

package recoverylock

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRecoveryLockReleaseManifest(t *testing.T) {
	_, err := parseManifest(paramsFile, listedFile, false)
	require.NoError(t, err)
}

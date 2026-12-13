package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
)

func TestParamsValidateReputation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		floor    uint32
		baseline uint32
		valid    bool
	}{
		{"defaults", 2000, 5000, true},
		{"zero", 0, 0, true},
		{"max baseline", 2000, 10000, true},
		{"baseline above score scale", 2000, 10001, false},
		{"max floor", 100000, 5000, true},
		{"floor too high", 100001, 5000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := types.DefaultParams()
			p.ReputationWeightingEnabled = true
			p.ReputationWeightFloor = tc.floor
			p.ReputationBaselineScore = tc.baseline
			if tc.valid {
				require.NoError(t, p.ValidateBasic())
			} else {
				require.Error(t, p.ValidateBasic())
			}
		})
	}
}

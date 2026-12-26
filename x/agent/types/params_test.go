package types_test

import (
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func TestParams_Validate(t *testing.T) {
	require.NoError(t, types.DefaultParams().Validate())
	require.Equal(t, uint64(50), types.DefaultParams().SpendRecipientAllowlistMax)
	require.Equal(t, uint64(8), types.DefaultParams().ValidationMaxResponsesPerRequest)
	require.Equal(t, uint64(32), types.DefaultParams().MaxSettleBatchSize)
	require.Equal(t, uint64(7200), types.DefaultParams().MaxTransferDeadlineHorizonBlocks)

	p := types.DefaultParams()
	p.PolicyRotationDelayBlocks = 0
	require.Error(t, p.Validate())

	p = types.DefaultParams()
	p.SpendRecipientAllowlistMax = 0
	require.Error(t, p.Validate())

	p = types.DefaultParams()
	p.MaxSettleBatchSize = 0
	require.Error(t, p.Validate())

	p = types.DefaultParams()
	p.ValidationMaxResponsesPerRequest = 0
	require.NoError(t, p.Validate())

	p = types.DefaultParams()
	p.MaxTransferDeadlineHorizonBlocks = 0
	require.Error(t, p.Validate())

	require.Equal(t, math.LegacyOneDec(), types.DefaultParams().ReputationRetentionPerBlock)
	for retention, valid := range map[string]bool{
		"1": true, "0.999999306852819": true, "0.000000000000000001": true,
		"0": false, "-0.5": false, "1.000000000000000001": false,
	} {
		p = types.DefaultParams()
		p.ReputationRetentionPerBlock = math.LegacyMustNewDecFromStr(retention)
		require.Equal(t, valid, p.Validate() == nil, retention)
	}
	// absent, as in a genesis file older than the field, means decay disabled
	p.ReputationRetentionPerBlock = math.LegacyDec{}
	require.NoError(t, p.Validate())
	require.Equal(t, math.LegacyOneDec(), p.WithDefaultRetention().ReputationRetentionPerBlock)
}

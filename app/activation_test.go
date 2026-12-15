package app_test

import (
	"testing"
	"time"

	circuitkeeper "cosmossdk.io/x/circuit/keeper"
	circuittypes "cosmossdk.io/x/circuit/types"
	cometbftproto "github.com/cometbft/cometbft/proto/tendermint/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

// The gate is driven by the real x/circuit msg server, because that is the only way the activation height is
// announced on chain: no new msg type ships with the release.
func TestActivationGateFlipsAtSentinelHeight(t *testing.T) {
	a := apptesting.Setup(t)

	const activationHeight = int64(4)

	ctx := a.NewContextLegacy(false, cometbftproto.Header{
		Height:  1,
		ChainID: apptesting.TestChainID,
		Time:    time.Now().UTC(),
	})

	_, err := circuitkeeper.NewMsgServerImpl(a.CircuitBreakerKeeper).TripCircuitBreaker(ctx, &circuittypes.MsgTripCircuitBreaker{
		Authority:   authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		MsgTypeUrls: []string{activation.SentinelKey(activationHeight)},
	})
	require.NoError(t, err)

	for h := int64(1); h <= activationHeight+2; h++ {
		blockCtx := ctx.WithBlockHeight(h).WithBlockTime(ctx.BlockTime().Add(time.Duration(h) * time.Second))

		_, err := a.BeginBlocker(blockCtx)
		require.NoError(t, err)

		require.Equal(t, h >= activationHeight, a.ActivationGate.IsActive(blockCtx), "height %d", h)
	}
}

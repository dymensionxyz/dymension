package app_test

import (
	"bytes"
	"encoding/json"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	bankutil "github.com/cosmos/cosmos-sdk/x/bank/testutil"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	agentkeeper "github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	agenttypes "github.com/dymensionxyz/dymension/v3/x/agent/types"
)

// A zero-height export rebases agent heartbeats and bounty clocks onto the
// restarted chain's height coordinates, so liveness and bounty ages survive the
// height reset. Validation request inclusion heights are history and stay.
func TestZeroHeightExportRebasesAgentHeights(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := a.NewContext(false)
	require.NoError(t, a.AgentKeeper.SetAgent(ctx, agenttypes.Agent{Id: "agent1", Active: true, LastActionHeight: 1}))
	hash, plainHash := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	g := agentkeeper.ExportGenesis(ctx, a.AgentKeeper)
	g.ValidationRequests = []agenttypes.ValidationRequest{
		{RequestHash: hash, Height: 1, Bounty: sdk.NewInt64Coin("adym", 5), BountyHeight: 1},
		{RequestHash: plainHash, Height: 1},
	}
	agentkeeper.InitGenesis(ctx, a.AgentKeeper, *g)
	require.NoError(t, bankutil.FundModuleAccount(ctx, a.BankKeeper, agenttypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin("adym", 5))))
	_, err := a.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 1})
	require.NoError(t, err)
	_, err = a.Commit()
	require.NoError(t, err)
	require.Equal(t, int64(1), a.LastBlockHeight())

	exported, err := a.ExportAppStateAndValidators(true, nil, []string{agenttypes.ModuleName})
	require.NoError(t, err)

	var state map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(exported.AppState, &state))
	var out agenttypes.GenesisState
	require.NoError(t, a.AppCodec().UnmarshalJSON(state[agenttypes.ModuleName], &out))
	require.Len(t, out.Agents, 1)
	require.Equal(t, int64(0), out.Agents[0].LastActionHeight)
	// The bounty clock moves from 1 to 0. The bounty-free request has no
	// clock to move: it stays 0 rather than becoming -1.
	wantBountyHeight := map[string]int64{string(hash): 0, string(plainHash): 0}
	require.Len(t, out.ValidationRequests, 2)
	for _, req := range out.ValidationRequests {
		require.Equal(t, int64(1), req.Height)
		require.Equal(t, wantBountyHeight[string(req.RequestHash)], req.BountyHeight)
	}
}

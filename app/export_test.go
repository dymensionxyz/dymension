package app_test

import (
	"bytes"
	"encoding/json"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	agentkeeper "github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	agenttypes "github.com/dymensionxyz/dymension/v3/x/agent/types"
)

// A zero-height export rebases agent heartbeats and validation request heights
// onto the restarted chain's height coordinates, so liveness and bounty ages
// survive the height reset.
func TestZeroHeightExportRebasesAgentHeights(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := a.NewContext(false)
	require.NoError(t, a.AgentKeeper.SetAgent(ctx, agenttypes.Agent{Id: "agent1", Active: true, LastActionHeight: 1}))
	hash := bytes.Repeat([]byte{1}, 32)
	g := agentkeeper.ExportGenesis(ctx, a.AgentKeeper)
	g.ValidationRequests = []agenttypes.ValidationRequest{{RequestHash: hash, Height: 1}}
	agentkeeper.InitGenesis(ctx, a.AgentKeeper, *g)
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
	require.Len(t, out.ValidationRequests, 1)
	require.Equal(t, int64(0), out.ValidationRequests[0].Height)
}

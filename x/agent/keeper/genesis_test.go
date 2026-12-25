package keeper_test

import (
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func TestGenesis_EscrowAndWindowStateRoundTrip(t *testing.T) {
	ctx, k, _ := setup(t)

	params := types.DefaultParams()
	params.AgentLivenessWindowBlocks = 100_800
	params.MaxSettleBatchSize = 7
	g := types.GenesisState{
		Params: params,
		Agents: []types.Agent{{
			Id:                     "a1",
			Owner:                  owner(t),
			Active:                 true,
			ActionSeq:              3,
			SpendDenom:             "adym",
			SpendLimitPerWindow:    math.NewInt(1000),
			SpendWindowBlocks:      10,
			SpendWindowStartHeight: 20,
			SpendWindowSpent:       math.NewInt(400),
			LastActionHeight:       17,
			// an unset Int round-trips as zero
			SpendLimitPerRecipientPerWindow: math.ZeroInt(),
		}},
		Escrows: []types.AgentEscrow{{
			AgentId: "a1",
			Balance: sdk.NewCoins(sdk.NewInt64Coin("adym", 600)),
		}},
	}
	keeper.InitGenesis(ctx, k, g)

	out := keeper.ExportGenesis(ctx, k)
	require.Equal(t, g.Params, out.Params)
	require.Equal(t, g.Agents, out.Agents)
	require.Equal(t, g.Escrows, out.Escrows)

	// the imported window state is live: 600 remaining in escrow, 600 left in
	// the window budget at heights within the stored bucket
	agent, found := k.GetAgent(ctx, "a1")
	require.True(t, found)
	require.Equal(t, math.NewInt(600), agent.RemainingWindowBudget(25))
	require.Equal(t, math.NewInt(600), k.GetEscrowBalance(ctx, "a1").AmountOf("adym"))
}

func TestGenesis_RecipientSpendRoundTripDropsStaleWindows(t *testing.T) {
	ctx, k, _ := setup(t)
	ctx = ctx.WithBlockHeight(25)
	current := sdk.AccAddress("current_recipient___").String()
	stale := sdk.AccAddress("stale_recipient_____").String()

	g := types.GenesisState{
		Params: types.DefaultParams(),
		Agents: []types.Agent{{
			Id:                              "a1",
			Owner:                           owner(t),
			Active:                          true,
			SpendDenom:                      "adym",
			SpendLimitPerWindow:             math.NewInt(1000),
			SpendWindowBlocks:               10,
			SpendWindowStartHeight:          20,
			SpendWindowSpent:                math.NewInt(300),
			SpendRecipientAllowlist:         []string{current, stale},
			SpendLimitPerRecipientPerWindow: math.NewInt(400),
		}},
		RecipientSpends: []types.RecipientSpend{
			{AgentId: "a1", Recipient: current, Window: types.RecipientSpendWindow{WindowStartHeight: 20, Spent: math.NewInt(300)}},
			{AgentId: "a1", Recipient: stale, Window: types.RecipientSpendWindow{WindowStartHeight: 10, Spent: math.NewInt(400)}},
		},
	}
	require.NoError(t, g.Validate())
	keeper.InitGenesis(ctx, k, g)

	out := keeper.ExportGenesis(ctx, k)
	require.Equal(t, g.RecipientSpends[:1], out.RecipientSpends)
	require.NoError(t, out.Validate())

	require.NoError(t, keeper.InvariantRecipientSpendWithinLimit(*k)(ctx))

	ctx2, k2, _ := setup(t)
	ctx2 = ctx2.WithBlockHeight(25)
	keeper.InitGenesis(ctx2, k2, *out)
	require.Equal(t, out.RecipientSpends, keeper.ExportGenesis(ctx2, k2).RecipientSpends)
}

// A zero-height restart must not reset heartbeat ages: block 1 of the new
// chain follows the export height, so every agent keeps its elapsed age.
func TestGenesis_ZeroHeightRebasePreservesHeartbeatAge(t *testing.T) {
	const exportHeight = 1_000_000
	ctx, k, _ := setup(t)
	ctx = ctx.WithBlockHeight(exportHeight)
	params := types.DefaultParams()
	params.AgentLivenessWindowBlocks = 100
	require.NoError(t, k.SetParams(ctx, params))
	require.NoError(t, k.SetAgent(ctx, types.Agent{Id: "stale", Owner: owner(t), Active: true, LastActionHeight: 900_000}))
	// age 99: on the old chain it is fresh at exportHeight+1 and stale after
	require.NoError(t, k.SetAgent(ctx, types.Agent{Id: "edge", Owner: owner(t), Active: true, LastActionHeight: exportHeight - 99}))
	require.False(t, k.IsAgentFresh(ctx.WithBlockHeight(exportHeight+1), "stale"))
	require.True(t, k.IsAgentFresh(ctx.WithBlockHeight(exportHeight+1), "edge"))
	require.False(t, k.IsAgentFresh(ctx.WithBlockHeight(exportHeight+2), "edge"))

	require.NoError(t, k.RebaseLastActionHeights(ctx, exportHeight))
	g := keeper.ExportGenesis(ctx, k)
	require.NoError(t, g.Validate())

	restarted, k2, _ := setup(t)
	keeper.InitGenesis(restarted, k2, *g)
	require.False(t, k2.IsAgentFresh(restarted.WithBlockHeight(1), "stale"))
	require.True(t, k2.IsAgentFresh(restarted.WithBlockHeight(1), "edge"))
	require.False(t, k2.IsAgentFresh(restarted.WithBlockHeight(2), "edge"))
}

// Recipient windows must keep the exact agent id through export and import,
// including ids that differ only inside a multi-byte rune or contain NUL.
func TestGenesis_RecipientSpendPreservesAgentIDBytes(t *testing.T) {
	ids := []string{"café", "cafè", "a\x00b"}
	recipient := sdk.AccAddress("shared_recipient____").String()
	g := types.GenesisState{Params: types.DefaultParams()}
	for i, id := range ids {
		g.Agents = append(g.Agents, types.Agent{
			Id:                              id,
			Owner:                           owner(t),
			Active:                          true,
			SpendDenom:                      "adym",
			SpendLimitPerWindow:             math.NewInt(1000),
			SpendWindowBlocks:               10,
			SpendWindowStartHeight:          20,
			SpendWindowSpent:                math.NewInt(int64(100 * (i + 1))),
			SpendRecipientAllowlist:         []string{recipient},
			SpendLimitPerRecipientPerWindow: math.NewInt(400),
		})
		g.RecipientSpends = append(g.RecipientSpends, types.RecipientSpend{
			AgentId:   id,
			Recipient: recipient,
			Window:    types.RecipientSpendWindow{WindowStartHeight: 20, Spent: math.NewInt(int64(100 * (i + 1)))},
		})
	}
	require.NoError(t, g.Validate())

	spentByAgent := func(spends []types.RecipientSpend) map[string]math.Int {
		m := map[string]math.Int{}
		for _, r := range spends {
			m[r.AgentId] = r.Window.Spent
		}
		return m
	}
	want := spentByAgent(g.RecipientSpends)

	ctx, k, _ := setup(t)
	ctx = ctx.WithBlockHeight(25)
	keeper.InitGenesis(ctx, k, g)
	out := keeper.ExportGenesis(ctx, k)
	require.Equal(t, want, spentByAgent(out.RecipientSpends))
	require.NoError(t, keeper.InvariantRecipientSpendWithinLimit(*k)(ctx))

	ctx2, k2, _ := setup(t)
	ctx2 = ctx2.WithBlockHeight(25)
	keeper.InitGenesis(ctx2, k2, *out)
	require.Equal(t, want, spentByAgent(keeper.ExportGenesis(ctx2, k2).RecipientSpends))
}

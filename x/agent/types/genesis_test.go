package types_test

import (
	"strings"
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func spendingAgent() types.Agent {
	return types.Agent{
		Id:                     "a1",
		Active:                 true,
		SpendDenom:             "adym",
		SpendLimitPerWindow:    math.NewInt(100),
		SpendWindowBlocks:      10,
		SpendWindowStartHeight: 20,
		SpendWindowSpent:       math.NewInt(40),
	}
}

func TestGenesisValidate(t *testing.T) {
	_, _, recipient := testdata.KeyTestPubAddr()
	_, _, otherRecipient := testdata.KeyTestPubAddr()
	valid := func() types.GenesisState {
		return types.GenesisState{
			Params: types.DefaultParams(),
			Agents: []types.Agent{spendingAgent()},
			Escrows: []types.AgentEscrow{
				{AgentId: "a1", Balance: sdk.NewCoins(sdk.NewInt64Coin("adym", 5))},
			},
		}
	}

	require.NoError(t, valid().Validate())
	require.NoError(t, types.DefaultGenesis().Validate())

	tests := []struct {
		name   string
		mutate func(*types.GenesisState)
	}{
		{"enabled agent with zero window blocks", func(g *types.GenesisState) { g.Agents[0].SpendWindowBlocks = 0 }},
		{"enabled agent with nil limit", func(g *types.GenesisState) { g.Agents[0].SpendLimitPerWindow = math.Int{} }},
		{"enabled agent with invalid denom", func(g *types.GenesisState) { g.Agents[0].SpendDenom = "1" }},
		{"window spent above limit", func(g *types.GenesisState) { g.Agents[0].SpendWindowSpent = math.NewInt(101) }},
		{"negative window spent", func(g *types.GenesisState) { g.Agents[0].SpendWindowSpent = math.NewInt(-1) }},
		{"window start not bucket-aligned", func(g *types.GenesisState) { g.Agents[0].SpendWindowStartHeight = 15 }},
		{"invalid spend recipient", func(g *types.GenesisState) { g.Agents[0].SpendRecipientAllowlist = []string{"invalid"} }},
		{"duplicate spend recipient", func(g *types.GenesisState) {
			g.Agents[0].SpendRecipientAllowlist = []string{recipient.String(), recipient.String()}
		}},
		{"equivalent case spend recipient", func(g *types.GenesisState) {
			g.Agents[0].SpendRecipientAllowlist = []string{recipient.String(), strings.ToUpper(recipient.String())}
		}},
		{"spend recipient allowlist above max", func(g *types.GenesisState) {
			g.Params.SpendRecipientAllowlistMax = 1
			g.Agents[0].SpendRecipientAllowlist = []string{recipient.String(), otherRecipient.String()}
		}},
		{"duplicate agent entry", func(g *types.GenesisState) { g.Agents = append(g.Agents, spendingAgent()) }},
		{"disabled agent with window blocks", func(g *types.GenesisState) {
			g.Agents[0] = types.Agent{Id: "a1", SpendWindowBlocks: 10}
		}},
		{"disabled agent with window state", func(g *types.GenesisState) {
			g.Agents[0] = types.Agent{Id: "a1", SpendWindowSpent: math.NewInt(1)}
		}},
		{"escrow for unknown agent", func(g *types.GenesisState) { g.Escrows[0].AgentId = "ghost" }},
		{"duplicate escrow entry", func(g *types.GenesisState) { g.Escrows = append(g.Escrows, g.Escrows[0]) }},
		{"empty escrow balance", func(g *types.GenesisState) { g.Escrows[0].Balance = sdk.NewCoins() }},
		{"invalid escrow balance", func(g *types.GenesisState) {
			g.Escrows[0].Balance = sdk.Coins{sdk.Coin{Denom: "adym", Amount: math.NewInt(-1)}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := valid()
			tc.mutate(&g)
			require.Error(t, g.Validate())
		})
	}
}

// TestGenesisValidate_RuntimeStatesAccepted ensures validation does not reject
// states the runtime actually produces: a freshly registered agent (nil Ints)
// and an exported disabled agent (zero-decoded Ints).
func TestGenesisValidate_RuntimeStatesAccepted(t *testing.T) {
	g := types.GenesisState{
		Params: types.DefaultParams(),
		Agents: []types.Agent{
			{Id: "fresh"},
			{Id: "exported-disabled", SpendLimitPerWindow: math.ZeroInt(), SpendWindowSpent: math.ZeroInt()},
		},
	}
	require.NoError(t, g.Validate())
}

// Imported requests follow the same optional-bounty rule as
// MsgRequestValidation, so genesis cannot hold a bounty the transaction path
// rejects.
func TestGenesisValidate_ValidationBounty(t *testing.T) {
	for name, tc := range map[string]struct {
		bounty  sdk.Coin
		claimed bool
		valid   bool
	}{
		"legacy request without bounty": {sdk.Coin{}, false, true},
		"refunded zero coin":            {sdk.NewInt64Coin("adym", 0), true, true},
		"open positive bounty":          {sdk.NewInt64Coin("adym", 7), false, true},
		"negative amount":               {sdk.Coin{Denom: "adym", Amount: math.NewInt(-1)}, false, false},
		"positive invalid denom":        {sdk.Coin{Denom: "1x", Amount: math.NewInt(7)}, false, false},
		"positive without denom":        {sdk.Coin{Amount: math.NewInt(7)}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := types.GenesisState{
				Params:             types.DefaultParams(),
				ValidationRequests: []types.ValidationRequest{{RequestHash: make([]byte, 32), Bounty: tc.bounty, BountyClaimed: tc.claimed}},
			}
			if tc.valid {
				require.NoError(t, g.Validate())
			} else {
				require.ErrorContains(t, g.Validate(), "bounty")
			}
		})
	}
}

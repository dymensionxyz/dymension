package keeper_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	testkeeper "github.com/dymensionxyz/dymension/v3/testutil/keeper"
	agenttypes "github.com/dymensionxyz/dymension/v3/x/agent/types"
	"github.com/dymensionxyz/dymension/v3/x/eibc/keeper"
	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
)

func (suite *KeeperTestSuite) fulfillWinner(orderSeq uint64, headerHash []byte, rng int64, addrs []sdk.AccAddress) uint64 {
	suite.SetupTest()
	suite.Ctx = suite.Ctx.WithBlockHeight(10).WithHeaderHash(headerHash)
	for _, addr := range addrs {
		apptesting.FundAccount(suite.App, suite.Ctx, addr, sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, math.NewInt(1_000_000))))
	}

	k := suite.App.EIBCKeeper
	for _, addr := range addrs[1:] {
		_, err := k.LPs.Create(suite.Ctx, &types.OnDemandLP{
			FundsAddr:  addr.String(),
			Rollapp:    rollappPacket.RollappId,
			Denom:      sdk.DefaultBondDenom,
			MaxPrice:   math.NewInt(100),
			MinFee:     math.LegacyZeroDec(),
			SpendLimit: math.NewInt(1_000),
		})
		suite.Require().NoError(err)
	}

	orderID := suite.orderWithSeq(orderSeq, addrs[0].String(), math.NewInt(90), math.NewInt(10))
	_, err := suite.msgServer.TryFulfillOnDemand(suite.Ctx, &types.MsgTryFulfillOnDemand{
		Signer:  addrs[0].String(),
		OrderId: orderID,
		Rng:     rng,
	})
	suite.Require().NoError(err)

	lps, err := k.LPs.GetAll(suite.Ctx)
	suite.Require().NoError(err)
	for _, lp := range lps {
		if lp.Spent.IsPositive() {
			return lp.Id
		}
	}
	suite.FailNow("no LP recorded spend")
	return 0
}

func (suite *KeeperTestSuite) TestTryFulfillOnDemandIgnoresCallerRNG() {
	addrs := apptesting.CreateRandomAccounts(3)
	winnerFromZero := suite.fulfillWinner(101, []byte("fixed-header"), 0, addrs)
	winnerFromOne := suite.fulfillWinner(101, []byte("fixed-header"), 1, addrs)
	suite.Require().Equal(winnerFromZero, winnerFromOne)
}

func (suite *KeeperTestSuite) TestTryFulfillOnDemandSeedDeterminismAndOrderVariation() {
	addrs := apptesting.CreateRandomAccounts(3)
	headerHash := []byte("fixed-header")
	winner := suite.fulfillWinner(201, headerHash, 0, addrs)
	suite.Require().Equal(winner, suite.fulfillWinner(201, headerHash, 0, addrs))

	winners := map[uint64]struct{}{}
	for seq := uint64(201); seq < 217; seq++ {
		winners[suite.fulfillWinner(seq, headerHash, 0, addrs)] = struct{}{}
	}
	suite.Require().Greater(len(winners), 1)
}

func (suite *KeeperTestSuite) TestTryFulfillOnDemandEmptyHeaderHashDeterministic() {
	addrs := apptesting.CreateRandomAccounts(3)
	winner := suite.fulfillWinner(301, nil, -1, addrs)
	suite.Require().Equal(winner, suite.fulfillWinner(301, nil, 42, addrs))
}

// agentOwner owns every agent registered by setReputation and funds every LP
// built by lpSet.
func agentOwner() string {
	return sdk.AccAddress([]byte("agent-owner_________")).String()
}

// lpSet builds compatible LP records with ids 1..n, LP i bound to agents[i-1]
// ("" = unbound), all funded by agentOwner.
func lpSet(agents ...string) []types.OnDemandLPRecord {
	ret := make([]types.OnDemandLPRecord, len(agents))
	for i, a := range agents {
		ret[i] = types.OnDemandLPRecord{Id: uint64(i + 1), Lp: &types.OnDemandLP{AgentId: a, FundsAddr: agentOwner()}}
	}
	return ret
}

func lpIDs(lps []types.OnDemandLPRecord) []uint64 {
	ret := make([]uint64, len(lps))
	for i, lp := range lps {
		ret[i] = lp.Id
	}
	return ret
}

// chainSeeds derives n fulfill seeds the way MsgTryFulfillOnDemand does, from
// distinct block header hashes.
func chainSeeds(ctx sdk.Context, n int) []uint64 {
	ret := make([]uint64, n)
	for i := range ret {
		ret[i] = keeper.DeterministicFulfillSeed(ctx.WithHeaderHash([]byte(fmt.Sprintf("header-%d", i))), "order")
	}
	return ret
}

func orderIDs(k keeper.Keeper, ctx sdk.Context, lps []types.OnDemandLPRecord, rng uint64) []uint64 {
	return lpIDs(k.OrderLPs(ctx, append([]types.OnDemandLPRecord(nil), lps...), rng))
}

func (suite *KeeperTestSuite) enableReputationWeighting() {
	p := suite.App.EIBCKeeper.GetParams(suite.Ctx)
	p.ReputationWeightingEnabled = true
	suite.App.EIBCKeeper.SetParams(suite.Ctx, p)
}

// setReputation registers agentID, owned by agentOwner, with the given
// reputation aggregate.
func (suite *KeeperTestSuite) setReputation(agentID string, count, scoreSum uint64) {
	suite.Require().NoError(suite.App.AgentKeeper.SetAgent(suite.Ctx, agenttypes.Agent{
		Id:     agentID,
		Owner:  agentOwner(),
		Active: true,
	}))
	suite.Require().NoError(suite.App.AgentKeeper.SetReputation(suite.Ctx, agenttypes.Reputation{
		AgentId:  agentID,
		Count:    count,
		ScoreSum: scoreSum,
	}))
}

// With weighting off (the default) the order is exactly the pre-existing
// rand.NewPCG shuffle, even when reputations exist.
func (suite *KeeperTestSuite) TestOrderLPsDisabledMatchesUniformShuffle() {
	suite.Require().False(suite.App.EIBCKeeper.GetParams(suite.Ctx).ReputationWeightingEnabled)
	suite.setReputation("hi", 1, 10000)
	for _, lps := range [][]types.OnDemandLPRecord{
		lpSet(),
		lpSet(""),
		lpSet("", "hi", ""),
		lpSet("hi", "", "lo", "", "", "hi", ""),
	} {
		for _, seed := range chainSeeds(suite.Ctx, 50) {
			want := append([]types.OnDemandLPRecord(nil), lps...)
			r := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec
			r.Shuffle(len(want), func(i, j int) { want[i], want[j] = want[j], want[i] })
			suite.Require().Equal(lpIDs(want), orderIDs(suite.App.EIBCKeeper, suite.Ctx, lps, seed))
		}
	}
}

func (suite *KeeperTestSuite) TestOrderLPsReputationDeterministic() {
	lps := lpSet("hi", "", "lo", "new", "", "hi")
	seeds := chainSeeds(suite.Ctx, 50)
	build := func() [][]uint64 {
		suite.SetupTest()
		suite.enableReputationWeighting()
		suite.setReputation("hi", 4, 36000)
		suite.setReputation("lo", 2, 1000)
		var ret [][]uint64
		for _, seed := range seeds {
			first := orderIDs(suite.App.EIBCKeeper, suite.Ctx, lps, seed)
			suite.Require().Equal(first, orderIDs(suite.App.EIBCKeeper, suite.Ctx, lps, seed))
			ret = append(ret, first)
		}
		return ret
	}
	suite.Require().Equal(build(), build())
}

func (suite *KeeperTestSuite) TestOrderLPsReputationBias() {
	suite.enableReputationWeighting()
	suite.setReputation("hi", 3, 30000)
	suite.setReputation("lo", 5, 0)
	lps := lpSet("hi", "lo")

	firsts := map[uint64]int{}
	for _, seed := range chainSeeds(suite.Ctx, 1000) {
		firsts[orderIDs(suite.App.EIBCKeeper, suite.Ctx, lps, seed)[0]]++
	}
	suite.T().Logf("first-place counts over 1000 seeds: avg10000=%d avg0=%d", firsts[1], firsts[2])
	suite.Require().Greater(firsts[1], firsts[2])
	suite.Require().GreaterOrEqual(firsts[2], 1, "weight floor must keep the zero-reputation LP selectable")
}

// Unbound LPs and agents without feedback (no record, or count 0) all weigh in
// at the baseline, so swapping one for another never changes the order.
func (suite *KeeperTestSuite) TestOrderLPsColdStartIsBaseline() {
	suite.enableReputationWeighting()
	suite.setReputation("zero", 0, 9999) // count 0: the stale sum must be ignored
	suite.setReputation("hi", 1, 10000)
	for _, seed := range chainSeeds(suite.Ctx, 200) {
		want := orderIDs(suite.App.EIBCKeeper, suite.Ctx, lpSet("", "", "hi"), seed)
		suite.Require().Equal(want, orderIDs(suite.App.EIBCKeeper, suite.Ctx, lpSet("zero", "", "hi"), seed))
		suite.Require().Equal(want, orderIDs(suite.App.EIBCKeeper, suite.Ctx, lpSet("", "unknown", "hi"), seed))
	}
}

// An agent's score is credited only to LPs funded by the agent's owner. An LP
// written straight to the store (as records created before this upgrade are)
// that names someone else's well-rated agent competes at baseline.
func (suite *KeeperTestSuite) TestOrderLPsReputationOnlyForAgentOwner() {
	suite.enableReputationWeighting()
	suite.setReputation("hi", 1, types.MaxReputationScore)
	k := suite.App.EIBCKeeper
	stranger := sdk.AccAddress([]byte("unrelated-lp________")).String()
	for _, lp := range []types.OnDemandLP{
		{FundsAddr: agentOwner(), AgentId: "hi"},
		{FundsAddr: stranger, AgentId: "hi"},
		{FundsAddr: stranger},
	} {
		_, err := k.LPs.Create(suite.Ctx, &lp)
		suite.Require().NoError(err)
	}
	stored, err := k.LPs.GetAll(suite.Ctx)
	suite.Require().NoError(err)
	lps := make([]types.OnDemandLPRecord, len(stored))
	for i, lp := range stored {
		lps[i] = *lp
	}
	unbind := func(id uint64) []types.OnDemandLPRecord {
		ret := make([]types.OnDemandLPRecord, len(lps))
		for i, lp := range lps {
			cp := *lp.Lp
			if lp.Id == id {
				cp.AgentId = ""
			}
			ret[i] = types.OnDemandLPRecord{Id: lp.Id, Lp: &cp}
		}
		return ret
	}

	ownerScored := false
	for _, seed := range chainSeeds(suite.Ctx, 200) {
		got := orderIDs(k, suite.Ctx, lps, seed)
		suite.Require().Equal(orderIDs(k, suite.Ctx, unbind(lps[1].Id), seed), got, "unrelated LP must not get the agent's score")
		if !slices.Equal(orderIDs(k, suite.Ctx, unbind(lps[0].Id), seed), got) {
			ownerScored = true
		}
	}
	suite.Require().True(ownerScored, "owner-funded LP must get the agent's score")
}

// An average above the score scale is clamped to the maximum.
func (suite *KeeperTestSuite) TestOrderLPsReputationClamp() {
	suite.enableReputationWeighting()
	suite.setReputation("max", 1, types.MaxReputationScore)
	suite.setReputation("over", 1, 50*types.MaxReputationScore)
	for _, seed := range chainSeeds(suite.Ctx, 200) {
		suite.Require().Equal(
			orderIDs(suite.App.EIBCKeeper, suite.Ctx, lpSet("max", ""), seed),
			orderIDs(suite.App.EIBCKeeper, suite.Ctx, lpSet("over", ""), seed),
		)
	}
}

// A keeper built without SetAgentKeeper treats every LP at the baseline.
func TestOrderLPsReputationNilAgentKeeper(t *testing.T) {
	k, ctx := testkeeper.EIBCKeeper(t)
	p := types.DefaultParams()
	p.ReputationWeightingEnabled = true
	k.SetParams(ctx, p)
	for _, seed := range chainSeeds(ctx, 200) {
		require.Equal(t,
			orderIDs(*k, ctx, lpSet("", "", ""), seed),
			orderIDs(*k, ctx, lpSet("a", "", "b"), seed),
		)
	}
}

// With weighting on, MsgTryFulfillOnDemand fills from the first LP of the
// weighted order for the chain-derived seed.
func (suite *KeeperTestSuite) TestTryFulfillOnDemandReputationWeighted() {
	suite.enableReputationWeighting()
	suite.Ctx = suite.Ctx.WithBlockHeight(10).WithHeaderHash([]byte("weighted-header"))
	k := suite.App.EIBCKeeper
	addrs := apptesting.AddTestAddrs(suite.App, suite.Ctx, 4, math.NewInt(1_000_000))
	for _, addr := range addrs[1:] {
		_, err := k.LPs.Create(suite.Ctx, &types.OnDemandLP{
			FundsAddr:  addr.String(),
			Rollapp:    rollappPacket.RollappId,
			Denom:      sdk.DefaultBondDenom,
			MaxPrice:   math.NewInt(100),
			MinFee:     math.LegacyZeroDec(),
			SpendLimit: math.NewInt(1_000),
		})
		suite.Require().NoError(err)
	}
	orderID := suite.orderWithSeq(401, addrs[0].String(), math.NewInt(90), math.NewInt(10))
	o, err := k.GetOutstandingOrder(suite.Ctx, orderID)
	suite.Require().NoError(err)
	compat, err := k.LPs.GetOrderCompatibleLPs(suite.Ctx, *o)
	suite.Require().NoError(err)
	want := k.OrderLPs(suite.Ctx, compat, keeper.DeterministicFulfillSeed(suite.Ctx, orderID))[0].Id

	_, err = suite.msgServer.TryFulfillOnDemand(suite.Ctx, &types.MsgTryFulfillOnDemand{
		Signer:  addrs[0].String(),
		OrderId: orderID,
	})
	suite.Require().NoError(err)
	winner, err := k.LPs.Get(suite.Ctx, want)
	suite.Require().NoError(err)
	suite.Require().True(winner.Spent.IsPositive())
}

func (suite *KeeperTestSuite) TestMigrate1to2SetsReputationDefaults() {
	k := suite.App.EIBCKeeper
	v1 := types.NewParams("week", math.LegacyMustNewDecFromStr("0.01"), math.LegacyMustNewDecFromStr("0.02"))
	k.SetParams(suite.Ctx, v1)

	suite.Require().NoError(keeper.NewMigrator(k).Migrate1to2(suite.Ctx))

	want := types.DefaultParams()
	want.EpochIdentifier = v1.EpochIdentifier
	want.TimeoutFee = v1.TimeoutFee
	want.ErrackFee = v1.ErrackFee
	suite.Require().Equal(want, k.GetParams(suite.Ctx))
	suite.Require().False(want.ReputationWeightingEnabled)
	suite.Require().EqualValues(2000, want.ReputationWeightFloor)
	suite.Require().EqualValues(5000, want.ReputationBaselineScore)
}

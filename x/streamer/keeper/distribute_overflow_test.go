package keeper_test

import (
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/osmosis-labs/osmosis/v15/x/gamm/pool-models/balancer"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	lockuptypes "github.com/dymensionxyz/dymension/v3/x/lockup/types"
	"github.com/dymensionxyz/dymension/v3/x/streamer/types"
)

const (
	lockDenom = "lpx"
	junkDenom = "junk"
)

// Adding to a gauge is permissionless, so anyone can park an arbitrarily large amount of a worthless denom on a
// gauge that a stream pays. The per lock reward used to overflow math.Int, and the panic came out of the streamer's
// EndBlock on every validator at once.
func (suite *KeeperTestSuite) TestGaugeOverflowDoesNotHaltEndBlock() {
	suite.Require().NoError(suite.App.CircuitBreakerKeeper.DisableList.Set(suite.Ctx, activation.DoneMarker))

	lp := suite.setupOverflowGauge(math.NewIntWithDecimal(1, 59))
	suite.requireMinValueCalcOK()

	suite.Require().NoError(suite.App.StreamerKeeper.EndBlock(suite.Ctx))

	// the stream's own coin is unaffected by the junk sitting next to it in the gauge
	suite.Require().Equal(
		streamedAmount.String(),
		suite.App.BankKeeper.GetBalance(suite.Ctx, lp, sdk.DefaultBondDenom).Amount.String(),
	)
}

// The release is installed on validators one at a time, so until the gate opens the panic is still thrown, exactly
// as it is in the running release.
func (suite *KeeperTestSuite) TestGaugeOverflowPanicsEndBlockBeforeActivation() {
	suite.setupOverflowGauge(math.NewIntWithDecimal(1, 59))
	suite.requireMinValueCalcOK()

	suite.Require().Panics(func() {
		_ = suite.App.StreamerKeeper.EndBlock(suite.Ctx)
	})
}

// The minimum distribution value of a reward denom is computed by the osmosis fork, which panics on a Dec overflow
// for a denom pooled in an absurd amount. That must not take the other reward denoms of the same gauge down with it.
func (suite *KeeperTestSuite) TestGaugeMinValueOverflowDoesNotAbortDistribution() {
	suite.Require().NoError(suite.App.CircuitBreakerKeeper.DisableList.Set(suite.Ctx, activation.DoneMarker))

	lp := suite.setupOverflowGauge(math.NewIntWithDecimal(1, 62))
	suite.requireMinValueCalcPanics()

	suite.Require().NoError(suite.App.StreamerKeeper.EndBlock(suite.Ctx))

	suite.Require().Equal(
		streamedAmount.String(),
		suite.App.BankKeeper.GetBalance(suite.Ctx, lp, sdk.DefaultBondDenom).Amount.String(),
	)
	// the denom whose minimum value could not be computed stays put, it is not forwarded anywhere
	suite.Require().True(suite.App.BankKeeper.GetBalance(suite.Ctx, lp, junkDenom).IsZero())
}

func (suite *KeeperTestSuite) TestGaugeMinValueOverflowPanicsBeforeActivation() {
	suite.setupOverflowGauge(math.NewIntWithDecimal(1, 62))
	suite.requireMinValueCalcPanics()

	suite.Require().Panics(func() {
		_ = suite.App.StreamerKeeper.EndBlock(suite.Ctx)
	})
}

// comfortably above the minimum distribution value the attack scenario sets
var streamedAmount = math.NewIntWithDecimal(1, 18)

// builds the attack: a locker on a stream fed gauge, and a junk denom which is a registered fee token (any pool
// against the base denom registers one) donated to the same gauge in the given amount
func (suite *KeeperTestSuite) setupOverflowGauge(junkAmt math.Int) sdk.AccAddress {
	suite.T().Helper()

	lp := apptesting.CreateRandomAccounts(1)[0]
	attacker := apptesting.CreateRandomAccounts(1)[0]
	locked := sdk.NewCoin(lockDenom, math.NewIntWithDecimal(1, 23))

	suite.FundAcc(lp, sdk.NewCoins(locked))
	gaugeID, err := suite.App.IncentivesKeeper.CreateAssetGauge(
		suite.Ctx, true, suite.App.AccountKeeper.GetModuleAddress(types.ModuleName), sdk.Coins{},
		lockuptypes.QueryCondition{Denom: lockDenom}, time.Now().Add(-time.Hour), 1,
	)
	suite.Require().NoError(err)
	_, err = suite.App.LockupKeeper.CreateLock(suite.Ctx, lp, sdk.NewCoins(locked), time.Minute)
	suite.Require().NoError(err)

	suite.FundAcc(attacker, sdk.NewCoins(
		sdk.NewCoin(junkDenom, junkAmt),
		sdk.NewCoin(sdk.DefaultBondDenom, math.NewIntWithDecimal(1, 24)),
	))
	pool := balancer.NewMsgCreateBalancerPool(attacker,
		balancer.PoolParams{SwapFee: math.LegacyNewDecWithPrec(1, 2), ExitFee: math.LegacyZeroDec()},
		[]balancer.PoolAsset{
			{Weight: math.NewInt(1), Token: sdk.NewCoin(junkDenom, junkAmt)},
			{Weight: math.NewInt(1), Token: sdk.NewCoin(sdk.DefaultBondDenom, math.NewIntWithDecimal(1, 20))},
		}, "")
	_, err = suite.App.PoolManagerKeeper.CreatePool(suite.Ctx, pool)
	suite.Require().NoError(err)
	_, err = suite.App.TxFeesKeeper.GetFeeToken(suite.Ctx, junkDenom)
	suite.Require().NoError(err)

	params := suite.App.IncentivesKeeper.GetParams(suite.Ctx)
	params.MinValueForDistribution = sdk.NewCoin(sdk.DefaultBondDenom, math.NewIntWithDecimal(1, 16))
	suite.App.IncentivesKeeper.SetParams(suite.Ctx, params)

	suite.FundAcc(attacker, sdk.NewCoins(sdk.NewCoin(junkDenom, junkAmt)))
	gauge, err := suite.App.IncentivesKeeper.GetGaugeByID(suite.Ctx, gaugeID)
	suite.Require().NoError(err)
	suite.Require().NoError(suite.App.IncentivesKeeper.AddToGaugeRewards(
		suite.Ctx, attacker, sdk.NewCoins(sdk.NewCoin(junkDenom, junkAmt)), gauge))

	suite.CreateStream([]types.DistrRecord{{GaugeId: gaugeID, Weight: math.NewInt(1)}},
		sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, streamedAmount)), time.Now().Add(-time.Minute), "day", 1)
	suite.Require().NoError(suite.App.StreamerKeeper.BeforeEpochStart(suite.Ctx, "day"))

	return lp
}

func (suite *KeeperTestSuite) requireMinValueCalcPanics() {
	suite.T().Helper()

	minValue := suite.App.IncentivesKeeper.GetParams(suite.Ctx).MinValueForDistribution
	suite.Require().Panics(func() {
		_, _ = suite.App.TxFeesKeeper.CalcBaseInCoin(suite.Ctx, minValue, junkDenom)
	}, "the scenario is only meaningful if the fork's own calculation blows up")
}

func (suite *KeeperTestSuite) requireMinValueCalcOK() {
	suite.T().Helper()

	minValue := suite.App.IncentivesKeeper.GetParams(suite.Ctx).MinValueForDistribution
	suite.Require().NotPanics(func() {
		_, err := suite.App.TxFeesKeeper.CalcBaseInCoin(suite.Ctx, minValue, junkDenom)
		suite.Require().NoError(err)
	}, "this scenario must fail in the reward arithmetic, not in the fork's own calculation")
}

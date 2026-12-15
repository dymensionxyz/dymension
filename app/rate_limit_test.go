package app_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	circuitkeeper "cosmossdk.io/x/circuit/keeper"
	circuittypes "cosmossdk.io/x/circuit/types"
	cometbftproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v8/types"
	transfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

const (
	rlChannel     = "channel-0"
	rlChannel24   = "channel-1"
	rlStartHourNo = uint64(10)
)

var rlQuotaDenom = sdk.DefaultBondDenom

// 10:30 is deliberately not on the hour, so the truncation in the re-seed is observable
var rlStart = time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)

func rlBaseCtx(a *app.App) sdk.Context {
	return a.NewContextLegacy(false, cometbftproto.Header{
		Height:  1,
		ChainID: apptesting.TestChainID,
		Time:    rlStart,
	})
}

// armGate announces the activation height the only way the release can: an entry in the x/circuit disable list,
// written by the real circuit msg server.
func armGate(t *testing.T, a *app.App, ctx sdk.Context, height int64) {
	t.Helper()
	_, err := circuitkeeper.NewMsgServerImpl(a.CircuitBreakerKeeper).TripCircuitBreaker(ctx, &circuittypes.MsgTripCircuitBreaker{
		Authority:   authtypes.NewModuleAddress(govtypes.ModuleName).String(),
		MsgTypeUrls: []string{activation.SentinelKey(height)},
	})
	require.NoError(t, err)
}

func beginBlock(t *testing.T, a *app.App, ctx sdk.Context, height int64, blockTime time.Time) {
	t.Helper()
	_, err := a.BeginBlocker(ctx.WithBlockHeight(height).WithBlockTime(blockTime))
	require.NoError(t, err)
}

func setRateLimit(a *app.App, ctx sdk.Context, channel string, durationHours uint64, outflow math.Int) {
	a.RateLimitingKeeper.SetRateLimit(ctx, ratelimittypes.RateLimit{
		Path:  &ratelimittypes.Path{Denom: rlQuotaDenom, ChannelId: channel},
		Quota: &ratelimittypes.Quota{MaxPercentSend: math.OneInt(), MaxPercentRecv: math.OneInt(), DurationHours: durationHours},
		Flow: &ratelimittypes.Flow{
			Inflow:       math.ZeroInt(),
			Outflow:      outflow,
			ChannelValue: a.BankKeeper.GetSupply(ctx, rlQuotaDenom).Amount,
		},
	})
}

func outflowOf(t *testing.T, a *app.App, ctx sdk.Context, channel string) math.Int {
	t.Helper()
	rl, found := a.RateLimitingKeeper.GetRateLimit(ctx, rlQuotaDenom, channel)
	require.True(t, found)
	return rl.Flow.Outflow
}

// rateLimitStore dumps the whole module substore, so a test can assert the new code wrote nothing at all.
func rateLimitStore(a *app.App, ctx sdk.Context) map[string]string {
	store := ctx.KVStore(a.GetKey(ratelimittypes.StoreKey))
	it := store.Iterator(nil, nil)
	defer it.Close() //nolint:errcheck

	out := map[string]string{}
	for ; it.Valid(); it.Next() {
		out[string(it.Key())] = string(it.Value())
	}
	return out
}

// Documents v4.0.3: the module's AppModule.BeginBlock has the pre 0.50 signature, so nothing ever advances the hour
// epoch and no quota is ever reset, however much block time passes.
func TestRateLimitEpochFrozenBeforeActivation(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	setRateLimit(a, ctx, rlChannel, 1, math.NewInt(500))
	before := rateLimitStore(a, ctx)
	beforeEpoch := a.RateLimitingKeeper.GetHourEpoch(ctx)

	// three hours of block time, far more than the one hour quota window
	for h := int64(1); h <= 6; h++ {
		beginBlock(t, a, ctx, h, rlStart.Add(time.Duration(h)*30*time.Minute))
	}

	require.Equal(t, beforeEpoch, a.RateLimitingKeeper.GetHourEpoch(ctx))
	require.Equal(t, math.NewInt(500), outflowOf(t, a, ctx, rlChannel))
	require.Equal(t, before, rateLimitStore(a, ctx), "the gate closed path must not write to the rate limit store")
}

// The activation step re-seeds the stale epoch. The gated begin block runs in the same block, after the step, and
// must find the epoch current rather than advance it again.
func TestRateLimitEpochReseededAtActivation(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	const activationHeight = int64(3)
	armGate(t, a, ctx, activationHeight)

	stale := a.RateLimitingKeeper.GetHourEpoch(ctx)
	require.Equal(t, uint64(0), stale.EpochNumber)

	var activationTime time.Time
	for h := int64(1); h <= activationHeight; h++ {
		activationTime = rlStart.Add(time.Duration(h-1) * time.Minute)
		beginBlock(t, a, ctx, h, activationTime)
	}

	epoch := a.RateLimitingKeeper.GetHourEpoch(ctx)
	require.Equal(t, rlStartHourNo, epoch.EpochNumber)
	require.Equal(t, time.Hour, epoch.Duration)
	require.Equal(t, activationTime.Truncate(time.Hour), epoch.EpochStartTime.UTC())
	require.Equal(t, activationHeight, epoch.EpochStartHeight)
}

// Once active the epoch advances one step per hour boundary. A quota resets on the boundary whose epoch number its
// duration divides, which is every boundary for a one hour quota and every 24th for a daily one.
func TestRateLimitEpochAdvancesAfterActivation(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	armGate(t, a, ctx, 1)
	beginBlock(t, a, ctx, 1, rlStart)
	require.True(t, a.ActivationGate.IsActive(ctx))

	setRateLimit(a, ctx, rlChannel, 1, math.NewInt(500))
	setRateLimit(a, ctx, rlChannel24, 24, math.NewInt(700))

	// still inside the 10:00 epoch
	beginBlock(t, a, ctx, 2, rlStart.Add(15*time.Minute))
	require.Equal(t, rlStartHourNo, a.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber)
	require.Equal(t, math.NewInt(500), outflowOf(t, a, ctx, rlChannel))

	// first block past 11:00 advances by exactly one and resets the hourly quota only
	beginBlock(t, a, ctx, 3, rlStart.Add(31*time.Minute))
	epoch := a.RateLimitingKeeper.GetHourEpoch(ctx)
	require.Equal(t, rlStartHourNo+1, epoch.EpochNumber)
	require.Equal(t, rlStart.Truncate(time.Hour).Add(time.Hour), epoch.EpochStartTime.UTC())
	require.Equal(t, int64(3), epoch.EpochStartHeight)
	require.Equal(t, math.ZeroInt(), outflowOf(t, a, ctx, rlChannel))
	require.Equal(t, math.NewInt(700), outflowOf(t, a, ctx, rlChannel24))

	// farFuture is strictly past the 00:00 boundary which opens epoch 24. The loop walks the epoch up to that
	// boundary, and the daily quota has to survive every boundary it crosses on the way.
	farFuture := rlStart.Truncate(time.Hour).Add(14*time.Hour + 30*time.Minute)
	for h := int64(4); a.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber < 24; h++ {
		require.Equal(t, math.NewInt(700), outflowOf(t, a, ctx, rlChannel24),
			"daily quota reset at epoch %d", a.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber)
		require.Less(t, h, int64(40), "epoch is not advancing")
		beginBlock(t, a, ctx, h, farFuture)
	}

	epoch = a.RateLimitingKeeper.GetHourEpoch(ctx)
	require.Equal(t, uint64(24), epoch.EpochNumber)
	require.Equal(t, rlStart.Truncate(time.Hour).Add(14*time.Hour), epoch.EpochStartTime.UTC())
	require.Equal(t, math.ZeroInt(), outflowOf(t, a, ctx, rlChannel24))
}

// rlCatchUpCap mirrors the production iteration cap of the catch-up loop, hours in ten years.
const rlCatchUpCap = 10 * 365 * 24

// A gap in block time, from a halt or from the re-seed step having been discarded, is caught up inside one block.
// The module advances the epoch by one hour per call and resets, on each hour it lands on, the quotas whose duration
// in hours divides that epoch number: so the gap costs each quota at most one reset per window of its own which the
// gap crossed, not one per block and not one per hour.
func TestRateLimitEpochCatchesUpInOneBlock(t *testing.T) {
	for _, tc := range []struct {
		name           string
		gapHours       uint64
		dailyOutflow   math.Int
		dailyReasoning string
	}{
		{
			name:           "gap crossing two daily windows",
			gapHours:       50,
			dailyOutflow:   math.ZeroInt(),
			dailyReasoning: "epochs 24 and 48 are crossed, so the daily quota is reset",
		},
		{
			name:           "gap crossing no daily window",
			gapHours:       10,
			dailyOutflow:   math.NewInt(700),
			dailyReasoning: "no epoch number in 11..20 divides by 24, so the daily quota is untouched",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := apptesting.Setup(t)
			ctx := rlBaseCtx(a)

			armGate(t, a, ctx, 1)
			beginBlock(t, a, ctx, 1, rlStart)

			setRateLimit(a, ctx, rlChannel, 1, math.NewInt(500))
			setRateLimit(a, ctx, rlChannel24, 24, math.NewInt(700))

			beginBlock(t, a, ctx, 2, rlStart.Add(time.Duration(tc.gapHours)*time.Hour)) //nolint:gosec // test constant

			epoch := a.RateLimitingKeeper.GetHourEpoch(ctx)
			require.Equal(t, rlStartHourNo+tc.gapHours, epoch.EpochNumber, "the whole gap is caught up in one block")
			require.Equal(t, rlStart.Truncate(time.Hour).Add(time.Duration(tc.gapHours)*time.Hour), epoch.EpochStartTime.UTC()) //nolint:gosec // test constant
			require.Equal(t, int64(2), epoch.EpochStartHeight)
			require.Equal(t, math.ZeroInt(), outflowOf(t, a, ctx, rlChannel))
			require.Equal(t, tc.dailyOutflow, outflowOf(t, a, ctx, rlChannel24), tc.dailyReasoning)
		})
	}
}

// A stored epoch of zero duration never catches up: its end time is its start time, so every call advances it again.
// The cap is what stops that from spinning the block forever.
func TestRateLimitEpochCatchUpStopsAtCap(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	armGate(t, a, ctx, 1)
	beginBlock(t, a, ctx, 1, rlStart)

	epoch := a.RateLimitingKeeper.GetHourEpoch(ctx)
	epoch.Duration = 0
	a.RateLimitingKeeper.SetHourEpoch(ctx, epoch)

	beginBlock(t, a, ctx, 2, rlStart.Add(time.Minute))

	require.Equal(t, epoch.EpochNumber+rlCatchUpCap, a.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber)
}

// The re-seed needs a block time to aim the epoch at. Without one it fails, and the activation goes ahead with the
// epoch left stale: the catch-up loop then walks it forward from wherever it was.
func TestRateLimitReseedRejectsZeroBlockTime(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := a.NewContextLegacy(false, cometbftproto.Header{
		Height:  1,
		ChainID: apptesting.TestChainID,
	})
	require.True(t, ctx.BlockTime().IsZero())

	stale := a.RateLimitingKeeper.GetHourEpoch(ctx)
	armGate(t, a, ctx, 1)

	var errs []string
	a.ActivationGate.MaybeActivate(ctx.WithLogger(errorRecorder{Logger: ctx.Logger(), errs: &errs}))

	require.Equal(t, []string{"Activation step discarded."}, errs)
	require.True(t, a.ActivationGate.IsActive(ctx), "a discarded step must not hold the rules back")
	require.Equal(t, stale, a.RateLimitingKeeper.GetHourEpoch(ctx))
}

// The limiter is the transfer keeper's ICS4 wrapper, so this is the arm of the wrapper which every ICS20 send runs
// through once the channel keeper has assigned a sequence.
func TestRateLimitedSendRejectedUntilQuotaResets(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	armGate(t, a, ctx, 1)
	beginBlock(t, a, ctx, 1, rlStart)

	setRateLimit(a, ctx, rlChannel, 1, math.ZeroInt())

	// the quota is 1% of supply, so two sends of 0.6% each cannot both fit
	sixTenthsOfAPercent := a.BankKeeper.GetSupply(ctx, rlQuotaDenom).Amount.MulRaw(6).QuoRaw(1000)
	send := func(ctx sdk.Context) error {
		data := transfertypes.NewFungibleTokenPacketData(
			rlQuotaDenom, sixTenthsOfAPercent.String(), apptesting.Alice, apptesting.Alice, "")
		return a.RateLimitingKeeper.SendRateLimitedPacket(ctx, channeltypes.Packet{
			Sequence:      1,
			SourcePort:    transfertypes.PortID,
			SourceChannel: rlChannel,
			Data:          transfertypes.ModuleCdc.MustMarshalJSON(&data),
		})
	}

	require.NoError(t, send(ctx))
	require.ErrorIs(t, send(ctx), ratelimittypes.ErrQuotaExceeded)

	beginBlock(t, a, ctx, 2, rlStart.Add(31*time.Minute))
	require.Equal(t, math.ZeroInt(), outflowOf(t, a, ctx, rlChannel))

	require.NoError(t, send(ctx))
}

// A begin blocker must never halt the chain. A rate limit with no quota makes the module's loop dereference a nil
// pointer after it has already written the advanced epoch, so this covers both the panic and the discarded write.
func TestRateLimitBeginBlockPanicIsContained(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	armGate(t, a, ctx, 1)
	beginBlock(t, a, ctx, 1, rlStart)

	a.RateLimitingKeeper.SetRateLimit(ctx, ratelimittypes.RateLimit{
		Path: &ratelimittypes.Path{Denom: rlQuotaDenom, ChannelId: rlChannel},
		Flow: &ratelimittypes.Flow{Inflow: math.ZeroInt(), Outflow: math.ZeroInt(), ChannelValue: math.OneInt()},
	})
	seeded := a.RateLimitingKeeper.GetHourEpoch(ctx)
	require.True(t, a.ActivationGate.IsActive(ctx))

	panicCtx, _ := ctx.WithBlockHeight(2).WithBlockTime(rlStart.Add(31 * time.Minute)).CacheContext()
	require.Panics(t, func() { a.RateLimitingKeeper.BeginBlocker(panicCtx) }, "the injected condition must really panic")

	beginBlock(t, a, ctx, 2, rlStart.Add(31*time.Minute))

	require.Equal(t, seeded, a.RateLimitingKeeper.GetHourEpoch(ctx), "the epoch advance must be discarded with the panic")
}

// The other way the module panics: without the hour epoch object it cannot even start.
func TestRateLimitBeginBlockMissingEpochIsContained(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := rlBaseCtx(a)

	armGate(t, a, ctx, 1)
	beginBlock(t, a, ctx, 1, rlStart)

	setRateLimit(a, ctx, rlChannel, 1, math.NewInt(500))
	ctx.KVStore(a.GetKey(ratelimittypes.StoreKey)).Delete(ratelimittypes.HourEpochKey)
	before := rateLimitStore(a, ctx)
	require.True(t, a.ActivationGate.IsActive(ctx))

	beginBlock(t, a, ctx, 2, rlStart.Add(31*time.Minute))

	require.Equal(t, before, rateLimitStore(a, ctx))
	require.False(t, ctx.KVStore(a.GetKey(ratelimittypes.StoreKey)).Has(ratelimittypes.HourEpochKey))
}

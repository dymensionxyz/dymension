package app

import (
	"errors"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v8/types"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

// rateLimitEpochCatchUpCap bounds the catch-up loop below. One call of the module's begin blocker advances the hour
// epoch by at most one hour, so a gap of block time costs one call per hour of the gap. A year of hours keeps the
// work of one block bounded; a gap longer than that is not lost, it simply carries on being caught up on the next
// block, and the cap is what stops a store which kept reporting an advancing epoch from spinning a block forever.
const rateLimitEpochCatchUpCap = 24 * 366

// beginBlockRateLimiting advances the rate limiting module's hourly epoch and resets the quotas which expired with
// it. The module's own AppModule.BeginBlock has the pre 0.50 signature, so the module manager never calls it and
// the epoch has never advanced; calling the keeper is the only thing which makes a quota ever reset.
//
// It must not be able to halt the chain. A discarded run leaves the epoch and every flow exactly where they were,
// which closes transfers off rather than opening them, so failing shut is safe.
func (app *App) beginBlockRateLimiting(ctx sdk.Context) {
	if !app.ActivationGate.IsActive(ctx) {
		return
	}
	if err := activation.ApplyInCache(ctx, app.catchUpRateLimitEpochs); err != nil {
		ctx.Logger().Error("Rate limit begin block discarded.", "height", ctx.BlockHeight(), "error", err)
	}
}

// catchUpRateLimitEpochs brings the hour epoch up to the current block time within this block. The module's begin
// blocker steps the epoch by one hour at most and resets the quotas which that hour expired, so after a long gap in
// block time a single call per block would reset quotas on block after block; calling it until the epoch stops
// moving spends that catch-up in one block instead.
func (app *App) catchUpRateLimitEpochs(ctx sdk.Context) error {
	epoch := app.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber
	for range rateLimitEpochCatchUpCap {
		app.RateLimitingKeeper.BeginBlocker(ctx)

		advanced := app.RateLimitingKeeper.GetHourEpoch(ctx).EpochNumber
		if advanced == epoch {
			return nil
		}
		epoch = advanced
	}
	ctx.Logger().Error("Rate limit epoch catch up stopped at its iteration cap.", "height", ctx.BlockHeight(), "epoch", epoch)
	return nil
}

// reseedRateLimitHourEpoch points the hour epoch at the activation block. The stored epoch has been frozen at its
// genesis seed ever since the module was wired, so without a re-seed the first gated block would walk the epoch
// through the thousands of hours which have passed since, resetting on each of them the quotas whose duration in
// hours divides the epoch number it lands on.
//
// The values are the ones the module's own InitGenesis writes for a chain which has no epoch yet.
func (a *AppKeepers) reseedRateLimitHourEpoch(ctx sdk.Context) error {
	blockTime := ctx.BlockTime()
	if blockTime.IsZero() {
		return errors.New("block time is zero, cannot seed the rate limit hour epoch")
	}
	a.RateLimitingKeeper.SetHourEpoch(ctx, ratelimittypes.HourEpoch{
		EpochNumber:      uint64(blockTime.Hour()), //nolint:gosec // the hour of a day is 0 to 23
		Duration:         time.Hour,
		EpochStartTime:   blockTime.Truncate(time.Hour),
		EpochStartHeight: ctx.BlockHeight(),
	})
	return nil
}

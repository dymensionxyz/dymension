package app

import (
	"errors"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v8/types"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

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
	if err := activation.ApplyInCache(ctx, func(cacheCtx sdk.Context) error {
		app.RateLimitingKeeper.BeginBlocker(cacheCtx)
		return nil
	}); err != nil {
		ctx.Logger().Error("Rate limit begin block discarded.", "height", ctx.BlockHeight(), "error", err)
	}
}

// reseedRateLimitHourEpoch points the hour epoch at the activation block. The stored epoch has been frozen at its
// genesis seed ever since the module was wired, and the module advances at most one epoch per block, so without a
// re-seed it would spend thousands of blocks catching up and reset every quota on each of them.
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

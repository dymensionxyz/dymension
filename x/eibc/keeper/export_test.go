package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
)

func (k Keeper) OrderLPs(ctx sdk.Context, lps []types.OnDemandLPRecord, rng uint64) []types.OnDemandLPRecord {
	return k.orderLPs(ctx, lps, rng)
}

func DeterministicFulfillSeed(ctx sdk.Context, orderID string) uint64 {
	return deterministicFulfillSeed(ctx, orderID)
}

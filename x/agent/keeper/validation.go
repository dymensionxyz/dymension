package keeper

import (
	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func (k Keeper) GetValidationRequest(ctx sdk.Context, hash []byte) (types.ValidationRequest, bool) {
	v, err := k.validationRequests.Get(ctx, hash)
	return v, err == nil
}

func (k Keeper) GetValidationResponse(ctx sdk.Context, hash []byte, seq uint64) (types.ValidationResponse, bool) {
	v, err := k.validationResponses.Get(ctx, collections.Join(hash, seq))
	return v, err == nil
}

// RebaseBountyHeights re-expresses every bounty clock relative to height for a
// zero-height export, on the same terms as RebaseLastActionHeights, so an open
// bounty keeps exactly its remaining claim window across the restart and an
// expired one stays expired. Request inclusion heights are history and are
// left untouched. Values are collected before writing so the store is never
// written while an iterator is open.
func (k Keeper) RebaseBountyHeights(ctx sdk.Context, height int64) error {
	iter, err := k.validationRequests.Iterate(ctx, nil)
	if err != nil {
		return err
	}
	reqs, err := iter.Values()
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if !types.HasBounty(req.Bounty) {
			continue
		}
		req.BountyHeight -= height
		if err := k.validationRequests.Set(ctx, req.RequestHash, req); err != nil {
			return err
		}
	}
	return nil
}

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

// RebaseValidationRequestHeights re-expresses every validation request's height
// relative to height for a zero-height export, on the same terms as
// RebaseLastActionHeights. The request height is the bounty clock, so an open
// bounty keeps exactly its remaining claim window across the restart and an
// expired one stays expired. Values are collected before writing so the store
// is never written while an iterator is open.
func (k Keeper) RebaseValidationRequestHeights(ctx sdk.Context, height int64) error {
	iter, err := k.validationRequests.Iterate(ctx, nil)
	if err != nil {
		return err
	}
	reqs, err := iter.Values()
	if err != nil {
		return err
	}
	for _, req := range reqs {
		req.Height -= height
		if err := k.validationRequests.Set(ctx, req.RequestHash, req); err != nil {
			return err
		}
	}
	return nil
}

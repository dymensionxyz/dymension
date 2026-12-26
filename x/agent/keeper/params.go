package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func (k Keeper) SetParams(ctx sdk.Context, params types.Params) error {
	return k.params.Set(ctx, params.WithDefaultRetention())
}

func (k Keeper) GetParams(ctx sdk.Context) (types.Params, error) {
	params, err := k.params.Get(ctx)
	if err != nil {
		return types.Params{}, err
	}
	return params.WithDefaultRetention(), nil
}

func (k Keeper) AgentRegistrationFee(ctx sdk.Context) (sdk.Coin, error) {
	p, err := k.GetParams(ctx)
	if err != nil {
		return sdk.Coin{}, err
	}
	return p.AgentRegistrationFee, nil
}

func (k Keeper) PolicyRotationDelayBlocks(ctx sdk.Context) (uint64, error) {
	p, err := k.GetParams(ctx)
	if err != nil {
		return 0, err
	}
	return p.PolicyRotationDelayBlocks, nil
}

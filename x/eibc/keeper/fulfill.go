package keeper

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
	"github.com/dymensionxyz/sdk-utils/utils/uevent"
)

// basic i.e. not authorized
func (k Keeper) fulfillBasic(ctx sdk.Context,
	o *types.DemandOrder,
	fulfiller sdk.AccAddress,
) error {
	err := k.fulfill(ctx, o, fulfillArgs{
		FundsSource: fulfiller,
		Fulfiller:   fulfiller,
	})
	if err != nil {
		return err
	}

	if err = uevent.EmitTypedEvent(ctx, types.GetFulfilledEvent(o)); err != nil {
		return fmt.Errorf("emit event: %w", err)
	}

	return nil
}

// refundsForwardedPacket reports whether the order refunds a hub to rollapp packet which the packet forward
// middleware sent on behalf of an incoming packet. The refund of such a packet is paid by the middleware to the
// origin chain when the packet is finalized, not to the order's recipient, which is the middleware's keyless
// intermediate account.
func (k Keeper) refundsForwardedPacket(ctx sdk.Context, o *types.DemandOrder) (bool, error) {
	// a recv order's packet was sent by the rollapp, so its port, channel and sequence are the rollapp's and name
	// nothing in the hub's own forward index
	if o.Type == commontypes.RollappPacket_ON_RECV {
		return false, nil
	}
	packet, err := k.dack.GetRollappPacket(ctx, o.TrackingPacketKey)
	if err != nil {
		return false, errorsmod.Wrap(err, "get rollapp packet")
	}
	return k.pfm.IsForwardedPacket(ctx,
		packet.Packet.SourcePort, packet.Packet.SourceChannel, packet.Packet.Sequence), nil
}

type fulfillArgs struct {
	FundsSource sdk.AccAddress
	Fulfiller   sdk.AccAddress
}

func (k Keeper) fulfill(ctx sdk.Context,
	o *types.DemandOrder,
	args fulfillArgs,
) error {
	// the same condition is applied at order creation, but orders created before the gate opened are still in the
	// store and would otherwise stay fulfillable
	if k.gate.IsActive(ctx) {
		forwarded, err := k.refundsForwardedPacket(ctx, o)
		if err != nil {
			return err
		}
		if forwarded {
			return types.ErrOrderRefundsForwardedPacket
		}
	}

	if err := k.ensureAccount(ctx, args.FundsSource); err != nil {
		return errorsmod.Wrap(err, "ensure fulfiller account")
	}

	err := k.bk.SendCoins(ctx, args.FundsSource, o.GetRecipientBech32Address(), o.Price)
	if err != nil {
		return errorsmod.Wrap(err, "send coins")
	}

	o.FulfillerAddress = args.Fulfiller.String()
	err = k.SetDemandOrder(ctx, o)
	if err != nil {
		return err
	}

	err = k.hooks.AfterDemandOrderFulfilled(ctx, o, args.FundsSource.String())
	if err != nil {
		return err
	}

	return nil
}

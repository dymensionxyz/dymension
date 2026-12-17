package recoverylock

import (
	"strings"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	names "github.com/dymensionxyz/dymension/v3/x/dymns/types"
	eibctypes "github.com/dymensionxyz/dymension/v3/x/eibc/types"
	rollapps "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
)

type namePositions interface {
	GetDymName(sdk.Context, string) *names.DymName
	GetRollAppIdByAlias(sdk.Context, string) (string, bool)
	GetSellOrder(sdk.Context, string, names.AssetType) *names.SellOrder
	GetBuyOrder(sdk.Context, string) *names.BuyOrder
}

type rollappPositions interface {
	GetRollapp(sdk.Context, string) (rollapps.Rollapp, bool)
}

// BindPositions installs read-only ownership lookups for names and aliases.
func (l *Lock) BindPositions(n namePositions, r rollappPositions) {
	l.names = n
	l.rollapps = r
}

func (l *Lock) listedAddress(address string) bool {
	addr, err := decodeAddress(strings.ToLower(address))
	return err == nil && l.listed([]byte(addr))
}

func (l *Lock) checkPosition(ctx sdk.Context, msg sdk.Msg) error {
	switch m := msg.(type) {
	case *names.MsgPurchaseOrder:
		return l.checkSellOrder(ctx, m.AssetId, m.AssetType)
	case *names.MsgCompleteSellOrder:
		return l.checkSellOrder(ctx, m.AssetId, m.AssetType)
	case *names.MsgAcceptBuyOrder:
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		if order := l.names.GetBuyOrder(ctx, m.OrderId); order != nil && l.listedAddress(order.Buyer) {
			return refused("settlement would use a listed buyer's escrow")
		}
	}
	return nil
}

func (l *Lock) checkSellOrder(ctx sdk.Context, id string, kind names.AssetType) error {
	// Protection lookups do not alter gas charged by the underlying handler.
	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	switch kind {
	case names.TypeName:
		if name := l.names.GetDymName(ctx, id); name != nil && l.listedAddress(name.Owner) {
			return refused("settlement would transfer a listed account's name")
		}
	case names.TypeAlias:
		if rollappID, found := l.names.GetRollAppIdByAlias(ctx, id); found {
			if rollapp, found := l.rollapps.GetRollapp(ctx, rollappID); found && l.listedAddress(rollapp.Owner) {
				return refused("settlement would transfer a listed account's alias")
			}
		}
	}
	if order := l.names.GetSellOrder(ctx, id, kind); order != nil && order.HighestBid != nil && l.listedAddress(order.HighestBid.Bidder) {
		return refused("settlement would use a listed bidder's escrow")
	}
	return nil
}

type EIBCHooks struct{ Lock *Lock }

func (h EIBCHooks) AfterDemandOrderFulfilled(ctx sdk.Context, order *eibctypes.DemandOrder, recipient string) error {
	if h.Lock.active(ctx) && (h.Lock.listedAddress(order.Recipient) || h.Lock.listedAddress(recipient)) {
		return refused("order fulfillment involving a listed account is disabled")
	}
	return nil
}

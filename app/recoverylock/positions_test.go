package recoverylock

import (
	"bytes"
	"context"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"

	names "github.com/dymensionxyz/dymension/v3/x/dymns/types"
	eibctypes "github.com/dymensionxyz/dymension/v3/x/eibc/types"
	rollapps "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
)

type testPositions struct {
	name names.DymName
	sell names.SellOrder
	buy  names.BuyOrder
	roll rollapps.Rollapp
}

func (p *testPositions) GetDymName(sdk.Context, string) *names.DymName { return &p.name }

func (p *testPositions) GetSellOrder(sdk.Context, string, names.AssetType) *names.SellOrder {
	return &p.sell
}

func (p *testPositions) GetBuyOrder(sdk.Context, string) *names.BuyOrder { return &p.buy }

func (p *testPositions) GetRollAppIdByAlias(sdk.Context, string) (string, bool) { return "test", true }

func (p *testPositions) GetRollapp(sdk.Context, string) (rollapps.Rollapp, bool) {
	return p.roll, true
}

func TestRecoveryLockPositionSettlement(t *testing.T) {
	owner := bytes.Repeat([]byte{1}, 20)
	address, err := bech32.ConvertAndEncode(addressPrefix, owner)
	require.NoError(t, err)
	lock := New(&Config{listed: map[string]struct{}{string(owner): {}}, height: 5, expiry: 100}, nil, nil)
	positions := &testPositions{}
	lock.BindPositions(positions, positions)
	ctx := sdk.Context{}.WithContext(context.Background()).WithChainID(ChainID).
		WithBlockHeight(5).WithBlockTime(time.Unix(99, 0))

	purchase := &names.MsgPurchaseOrder{AssetId: "test", AssetType: names.TypeName}
	require.NoError(t, lock.checkPosition(ctx, purchase))
	positions.name.Owner = address
	require.ErrorContains(t, lock.checkPosition(ctx, purchase), "listed account's name")
	positions.name.Owner = ""
	positions.sell.HighestBid = &names.SellOrderBid{Bidder: address}
	require.ErrorContains(t, lock.checkPosition(ctx, &names.MsgCompleteSellOrder{
		AssetId: purchase.AssetId, AssetType: purchase.AssetType,
	}), "listed bidder's escrow")

	positions.buy.Buyer = address
	require.ErrorContains(t, lock.checkPosition(ctx, &names.MsgAcceptBuyOrder{OrderId: "test"}), "listed buyer's escrow")

	positions.roll.Owner = address
	purchase.AssetType = names.TypeAlias
	require.ErrorContains(t, lock.checkPosition(ctx, purchase), "listed account's alias")

	hook := EIBCHooks{Lock: lock}
	order := &eibctypes.DemandOrder{Recipient: address}
	require.Error(t, hook.AfterDemandOrderFulfilled(ctx, order, ""))
	require.NoError(t, hook.AfterDemandOrderFulfilled(ctx.WithBlockHeight(4), order, ""))
	require.NoError(t, hook.AfterDemandOrderFulfilled(ctx.WithBlockTime(time.Unix(100, 0)), order, ""))
}

package recoverylock

import (
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	porttypes "github.com/cosmos/ibc-go/v8/modules/core/05-port/types"
	"github.com/cosmos/ibc-go/v8/modules/core/exported"
	txfeestypes "github.com/osmosis-labs/osmosis/v15/x/txfees/types"

	denomutils "github.com/dymensionxyz/dymension/v3/utils/denom"
	rollapptypes "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
)

type rollappTransferReader interface {
	GetValidTransfer(sdk.Context, []byte, string, string) (rollapptypes.TransferData, error)
}

type bridgingFeeReader interface {
	BridgingFeeFromAmt(sdk.Context, math.Int) math.Int
}

type bridgingFeeKey struct{}

type receiveFee struct {
	from string
	to   string
	coin sdk.Coin
}

// ReceiveFees scopes the existing rollapp bridging fee to the validated
// incoming packet. The outer forwarding middleware never receives this context.
type ReceiveFees struct {
	porttypes.IBCModule
	Lock         *Lock
	Transfers    rollappTransferReader
	Fees         bridgingFeeReader
	FeeCollector sdk.AccAddress
}

func (m ReceiveFees) OnRecvPacket(ctx sdk.Context, packet channeltypes.Packet, relayer sdk.AccAddress) exported.Acknowledgement {
	if m.Lock.active(ctx) {
		var data transfertypes.FungibleTokenPacketData
		if err := transfertypes.ModuleCdc.UnmarshalJSON(packet.GetData(), &data); err == nil && m.Lock.listedAddress(data.Receiver) {
			ctx = m.withReceiveFee(ctx, packet, data)
		}
	}
	return m.IBCModule.OnRecvPacket(ctx, packet, relayer)
}

func (m ReceiveFees) withReceiveFee(ctx sdk.Context, packet channeltypes.Packet, data transfertypes.FungibleTokenPacketData) sdk.Context {
	transfer, err := m.Transfers.GetValidTransfer(ctx, packet.GetData(), packet.GetDestPort(), packet.GetDestChannel())
	if err != nil || !transfer.IsRollapp() {
		return ctx
	}
	owner, err := decodeAddress(transfer.Receiver)
	if err != nil {
		return ctx
	}
	fee := m.Fees.BridgingFeeFromAmt(ctx, transfer.MustAmountInt())
	denom := denomutils.GetIncomingTransferDenom(packet, data)
	return ctx.WithValue(bridgingFeeKey{}, receiveFee{
		from: owner, to: string(m.FeeCollector), coin: sdk.NewCoin(denom, fee),
	})
}

func FeeCollectorAddress(accountKeeper interface{ GetModuleAddress(string) sdk.AccAddress }) sdk.AccAddress {
	return accountKeeper.GetModuleAddress(txfeestypes.ModuleName)
}

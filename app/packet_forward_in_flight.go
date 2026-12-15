package app

import (
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	packetforwardtypes "github.com/cosmos/ibc-apps/middleware/packet-forward-middleware/v8/packetforward/types"
)

// packetForwardInFlight reads the packet forward middleware's in flight packet index. The middleware exposes only a
// get-and-clear, and a reader must not clear: the entry is consumed when the packet result is finally applied and
// the middleware refunds the origin chain itself.
type packetForwardInFlight struct {
	storeKey storetypes.StoreKey
}

func (p packetForwardInFlight) IsForwardedPacket(ctx sdk.Context, portID, channelID string, sequence uint64) bool {
	return ctx.KVStore(p.storeKey).Has(packetforwardtypes.RefundPacketKey(channelID, portID, sequence))
}

package ante

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	connectiontypes "github.com/cosmos/ibc-go/v8/modules/core/03-connection/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
)

// IBCRelayMsgTypeURLs is a chosen subset of the IBC core msgs which carry a counterparty proof or header: the
// packet, client update and handshake msgs which relayers send directly and which our ante handler validates in
// the tx which executes them. Governance has no use for them: it uses MsgRecoverClient and MsgIBCSoftwareUpgrade,
// which carry no proof and stay allowed. The channel upgrade msgs are left out on purpose: our callbacks do not act
// on them, and MsgChannelUpgradeCancel has a governance path.
var IBCRelayMsgTypeURLs = []string{
	sdk.MsgTypeURL(&channeltypes.MsgRecvPacket{}),
	sdk.MsgTypeURL(&channeltypes.MsgAcknowledgement{}),
	sdk.MsgTypeURL(&channeltypes.MsgTimeout{}),
	sdk.MsgTypeURL(&channeltypes.MsgTimeoutOnClose{}),
	sdk.MsgTypeURL(&clienttypes.MsgUpdateClient{}),
	sdk.MsgTypeURL(&channeltypes.MsgChannelOpenTry{}),
	sdk.MsgTypeURL(&channeltypes.MsgChannelOpenAck{}),
	sdk.MsgTypeURL(&channeltypes.MsgChannelOpenConfirm{}),
	sdk.MsgTypeURL(&channeltypes.MsgChannelCloseConfirm{}),
	sdk.MsgTypeURL(&connectiontypes.MsgConnectionOpenTry{}),
	sdk.MsgTypeURL(&connectiontypes.MsgConnectionOpenAck{}),
	sdk.MsgTypeURL(&connectiontypes.MsgConnectionOpenConfirm{}),
}

var ibcRelayMsgTypeURLSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(IBCRelayMsgTypeURLs))
	for _, url := range IBCRelayMsgTypeURLs {
		set[url] = struct{}{}
	}
	return set
}()

func isIBCRelayMsg(msg sdk.Msg) bool {
	_, ok := ibcRelayMsgTypeURLSet[sdk.MsgTypeURL(msg)]
	return ok
}

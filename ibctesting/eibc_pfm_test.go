package ibctesting_test

import (
	"encoding/json"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	ibctesting "github.com/cosmos/ibc-go/v8/testing"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
	eibctypes "github.com/dymensionxyz/dymension/v3/x/eibc/types"
)

// A hub->rollapp packet created by the packet forward middleware is sent by the middleware's keyless intermediate
// account, so an order refunding that account can never repay a fulfiller: the middleware refunds the origin chain
// itself when the packet is finalized.
func (s *eibcSuite) TestPFMForwardedTimeoutCreatesNoOrder() {
	s.runPFMForwardedTimeout(true)
}

// The release is installed on validators one at a time, so until the gate opens the order is still created, exactly
// as it was before the fix.
func (s *eibcSuite) TestPFMForwardedTimeoutCreatesOrderBeforeActivation() {
	s.runPFMForwardedTimeout(false)
}

func (s *eibcSuite) runPFMForwardedTimeout(active bool) {
	if active {
		s.Require().NoError(s.hubApp().CircuitBreakerKeeper.DisableList.Set(s.hubCtx(), activation.DoneMarker))
	}
	s.updateRollappState(uint64(s.rollappCtx().BlockHeight())) //nolint:gosec

	origPkt, fwdPkt, fwdData := s.forwardThroughHubToRollapp()

	s.coordinator.IncrementTimeBy(time.Minute)
	s.rollappChain().NextBlock()
	s.Require().NoError(s.path.EndpointA.UpdateClient())
	s.Require().NoError(s.path.EndpointA.TimeoutPacket(fwdPkt))

	order := s.timeoutOrder()

	if !active {
		s.Require().NotNil(order, "before activation the order is still created, which is what the fix addresses")
		s.Require().Equal(fwdData.Sender, order.Recipient)
		return
	}

	s.Require().Nil(order, "an order must not name the middleware's intermediate account as recipient")

	_, err := s.finalizeRollappState(1, uint64(s.rollappCtx().BlockHeight())) //nolint:gosec
	s.Require().NoError(err)
	s.finalizeRollappPacketsByAddress(fwdData.Sender)

	_, refunded := s.hubApp().IBCKeeper.ChannelKeeper.GetPacketAcknowledgement(
		s.hubCtx(), origPkt.DestinationPort, origPkt.DestinationChannel, origPkt.Sequence)
	s.Require().True(refunded, "the middleware must still acknowledge the original packet so the origin is refunded")
}

// An ordinary hub->rollapp timeout refunds an account which can repay a fulfiller, so it must keep creating orders.
func (s *eibcSuite) TestNonForwardedTimeoutStillCreatesOrder() {
	s.Require().NoError(s.hubApp().CircuitBreakerKeeper.DisableList.Set(s.hubCtx(), activation.DoneMarker))
	s.updateRollappState(uint64(s.rollappCtx().BlockHeight())) //nolint:gosec

	sender := s.hubChain().SenderAccount.GetAddress()
	coin := sdk.NewCoin(sdk.DefaultBondDenom, math.NewInt(1_000_000_000))
	msg := types.NewMsgTransfer(
		s.path.EndpointA.ChannelConfig.PortID, s.path.EndpointA.ChannelID, coin,
		sender.String(), s.rollappSender(), clienttypes.ZeroHeight(),
		uint64(s.hubCtx().BlockTime().Add(time.Second).UnixNano()), "", //nolint:gosec
	)
	res, err := s.hubChain().SendMsgs(msg)
	s.Require().NoError(err)
	pkt, err := ibctesting.ParsePacketFromEvents(res.GetEvents())
	s.Require().NoError(err)

	s.coordinator.IncrementTimeBy(time.Minute)
	s.rollappChain().NextBlock()
	s.Require().NoError(s.path.EndpointA.UpdateClient())
	s.Require().NoError(s.path.EndpointA.TimeoutPacket(pkt))

	order := s.timeoutOrder()
	s.Require().NotNil(order)
	s.Require().Equal(sender.String(), order.Recipient)
}

// sends cosmos -> hub -> rollapp, where the middleware creates the second leg, and returns the original packet, the
// forwarded packet and its data
func (s *eibcSuite) forwardThroughHubToRollapp() (channeltypes.Packet, channeltypes.Packet, types.FungibleTokenPacketData) {
	s.T().Helper()

	cosmosPath := s.newTransferPath(s.hubChain(), s.cosmosChain())
	s.coordinator.Setup(cosmosPath)

	memo, err := json.Marshal(map[string]any{"forward": map[string]any{
		"receiver": s.rollappSender(),
		"port":     s.path.EndpointA.ChannelConfig.PortID,
		"channel":  s.path.EndpointA.ChannelID,
		"timeout":  "1s",
		"retries":  0,
	}})
	s.Require().NoError(err)

	coin := sdk.NewCoin(sdk.DefaultBondDenom, math.NewInt(1_000_000_000))
	msg := types.NewMsgTransfer(
		cosmosPath.EndpointB.ChannelConfig.PortID, cosmosPath.EndpointB.ChannelID, coin,
		s.cosmosChain().SenderAccount.GetAddress().String(), "pfm",
		clienttypes.NewHeight(100, 110), 0, string(memo),
	)
	res, err := s.cosmosChain().SendMsgs(msg)
	s.Require().NoError(err)
	origPkt, err := ibctesting.ParsePacketFromEvents(res.GetEvents())
	s.Require().NoError(err)

	s.Require().NoError(cosmosPath.EndpointA.UpdateClient())
	recvRes, err := cosmosPath.EndpointA.RecvPacketWithResult(origPkt)
	s.Require().NoError(err)
	fwdPkt, err := ibctesting.ParsePacketFromEvents(recvRes.GetEvents())
	s.Require().NoError(err)

	var fwdData types.FungibleTokenPacketData
	s.Require().NoError(types.ModuleCdc.UnmarshalJSON(fwdPkt.Data, &fwdData))

	return origPkt, fwdPkt, fwdData
}

func (s *eibcSuite) timeoutOrder() *eibctypes.DemandOrder {
	s.T().Helper()

	orders, err := s.eibcK().ListAllDemandOrders(s.hubCtx())
	s.Require().NoError(err)
	for _, o := range orders {
		if o.Type == commontypes.RollappPacket_ON_TIMEOUT {
			return o
		}
	}
	return nil
}

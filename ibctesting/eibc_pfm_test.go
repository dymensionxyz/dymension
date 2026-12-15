package ibctesting_test

import (
	"encoding/json"
	"errors"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	packetforwardtypes "github.com/cosmos/ibc-apps/middleware/packet-forward-middleware/v8/packetforward/types"
	"github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	ibctesting "github.com/cosmos/ibc-go/v8/testing"
	"github.com/dymensionxyz/sdk-utils/utils/uevent"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
	delayedacktypes "github.com/dymensionxyz/dymension/v3/x/delayedack/types"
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

// The same applies to an error acknowledgement: the middleware refunds the origin chain on either outcome.
func (s *eibcSuite) TestPFMForwardedErrAckCreatesNoOrder() {
	s.runPFMForwardedErrAck(true)
}

func (s *eibcSuite) TestPFMForwardedErrAckCreatesOrderBeforeActivation() {
	s.runPFMForwardedErrAck(false)
}

func (s *eibcSuite) runPFMForwardedErrAck(active bool) {
	if active {
		s.activate()
	}
	s.updateRollappState(uint64(s.rollappCtx().BlockHeight())) //nolint:gosec

	_, fwdPkt, fwdData := s.forwardThroughHubToRollapp()

	ack := uevent.NewErrorAcknowledgement(s.hubCtx(), errors.New("rollapp rejected the transfer"))
	s.Require().NoError(s.path.EndpointB.WriteAcknowledgement(ack, fwdPkt))
	s.Require().NoError(s.path.EndpointA.AcknowledgePacket(fwdPkt, ack.Acknowledgement()))

	order := s.orderOfType(commontypes.RollappPacket_ON_ACK)

	if !active {
		s.Require().NotNil(order, "before activation the order is still created, which is what the fix addresses")
		s.Require().Equal(fwdData.Sender, order.Recipient)
		return
	}

	s.Require().Nil(order, "an order must not name the middleware's intermediate account as recipient")
}

func (s *eibcSuite) runPFMForwardedTimeout(active bool) {
	if active {
		s.activate()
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
	s.activate()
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
	return s.orderOfType(commontypes.RollappPacket_ON_TIMEOUT)
}

func (s *eibcSuite) orderOfType(t commontypes.RollappPacket_Type) *eibctypes.DemandOrder {
	s.T().Helper()

	orders, err := s.eibcK().ListAllDemandOrders(s.hubCtx())
	s.Require().NoError(err)
	for _, o := range orders {
		if o.Type == t {
			return o
		}
	}
	return nil
}

// activate opens the gate the way the release does on chain: a sentinel naming the next hub block, which that
// block's BeginBlock turns into the done marker once it has run the activation steps.
func (s *eibcSuite) activate() {
	s.T().Helper()

	next := s.hubCtx().BlockHeight()
	s.Require().NoError(s.hubApp().CircuitBreakerKeeper.DisableList.Set(s.hubCtx(), activation.SentinelKey(next)))
	s.coordinator.CommitBlock(s.hubChain())

	s.Require().True(s.hubApp().ActivationGate.IsActive(s.hubCtx()))
}

// forwardedTimeoutOrder produces, with the gate still closed, exactly the order the fix stops being created: a
// timeout refund of a packet the middleware forwarded. This is the order already on chain at activation.
func (s *eibcSuite) forwardedTimeoutOrder() *eibctypes.DemandOrder {
	s.T().Helper()

	s.updateRollappState(uint64(s.rollappCtx().BlockHeight())) //nolint:gosec

	_, fwdPkt, _ := s.forwardThroughHubToRollapp()

	s.coordinator.IncrementTimeBy(time.Minute)
	s.rollappChain().NextBlock()
	s.Require().NoError(s.path.EndpointA.UpdateClient())
	s.Require().NoError(s.path.EndpointA.TimeoutPacket(fwdPkt))

	order := s.timeoutOrder()
	s.Require().NotNil(order)
	return order
}

func (s *eibcSuite) fundWithOrderDenom(addr sdk.AccAddress, o *eibctypes.DemandOrder) {
	s.T().Helper()
	apptesting.FundAccount(s.hubApp(), s.hubCtx(), addr, o.Price.Add(o.Fee...))
}

// An order whose packet the middleware forwarded stays in the store across activation, so every fulfil entry point
// has to reject it: all three go through the keeper's fulfill, which is where the condition sits.
func (s *eibcSuite) TestPFMForwardedOrderNotFulfillableAfterActivation() {
	order := s.forwardedTimeoutOrder()
	s.activate()

	fulfiller := s.hubChain().SenderAccounts[1].SenderAccount.GetAddress()
	lp := s.hubChain().SenderAccounts[2].SenderAccount.GetAddress()
	s.fundWithOrderDenom(fulfiller, order)
	s.fundWithOrderDenom(lp, order)

	_, err := s.msgServer().FulfillOrder(s.hubCtx(), &eibctypes.MsgFulfillOrder{
		FulfillerAddress: fulfiller.String(),
		OrderId:          order.Id,
		ExpectedFee:      order.Fee[0].Amount.String(),
	})
	s.Require().ErrorIs(err, eibctypes.ErrOrderRefundsForwardedPacket, "direct fulfil")

	_, err = s.msgServer().FulfillOrderAuthorized(s.hubCtx(), &eibctypes.MsgFulfillOrderAuthorized{
		RollappId:          rollappChainID(),
		OrderId:            order.Id,
		Price:              order.Price,
		Amount:             order.Price[0].Amount.Add(order.Fee[0].Amount),
		ExpectedFee:        order.Fee[0].Amount.String(),
		OperatorFeeShare:   math.LegacyZeroDec(),
		OperatorFeeAddress: fulfiller.String(),
		LpAddress:          lp.String(),
	})
	s.Require().ErrorIs(err, eibctypes.ErrOrderRefundsForwardedPacket, "authorized fulfil")

	_, err = s.eibcK().LPs.Create(s.hubCtx(), &eibctypes.OnDemandLP{
		FundsAddr:  lp.String(),
		Rollapp:    rollappChainID(),
		Denom:      order.Denom(),
		MaxPrice:   order.Price[0].Amount,
		MinFee:     math.LegacyZeroDec(),
		SpendLimit: order.Price[0].Amount,
	})
	s.Require().NoError(err)

	_, err = s.msgServer().TryFulfillOnDemand(s.hubCtx(), &eibctypes.MsgTryFulfillOnDemand{
		Signer:  fulfiller.String(),
		OrderId: order.Id,
		Rng:     1,
	})
	s.Require().ErrorIs(err, eibctypes.ErrOrderRefundsForwardedPacket, "on demand fulfil")

	order, err = s.eibcK().GetDemandOrder(s.hubCtx(), commontypes.Status_PENDING, order.Id)
	s.Require().NoError(err)
	s.Require().False(order.IsFulfilled())
}

// v4.0.3 behaviour: the same order is fulfillable while the gate is closed.
func (s *eibcSuite) TestPFMForwardedOrderFulfillableBeforeActivation() {
	order := s.forwardedTimeoutOrder()

	fulfiller := s.hubChain().SenderAccounts[1].SenderAccount.GetAddress()
	s.fundWithOrderDenom(fulfiller, order)

	_, err := s.msgServer().FulfillOrder(s.hubCtx(), &eibctypes.MsgFulfillOrder{
		FulfillerAddress: fulfiller.String(),
		OrderId:          order.Id,
		ExpectedFee:      order.Fee[0].Amount.String(),
	})
	s.Require().NoError(err)

	order, err = s.eibcK().GetDemandOrder(s.hubCtx(), commontypes.Status_PENDING, order.Id)
	s.Require().NoError(err)
	s.Require().True(order.IsFulfilled())
}

// A recv order's packet was sent by the rollapp, so its source port, channel and sequence are the rollapp's and
// name nothing in the hub's own forward index. They can still collide with an entry in it, and the skip for recv
// orders is what keeps such a collision from blocking an ordinary order.
func (s *eibcSuite) TestRecvOrderFulfillableDespiteForwardIndexCollision() {
	s.activate()
	s.updateRollappState(uint64(s.rollappCtx().BlockHeight())) //nolint:gosec

	recipient := s.hubChain().SenderAccounts[1].SenderAccount.GetAddress()
	pkt := s.transferRollappToHub(s.path, s.rollappSender(), recipient.String(), "1000",
		delayedacktypes.CreateMemo("150", nil), false)

	order := s.orderOfType(commontypes.RollappPacket_ON_RECV)
	s.Require().NotNil(order)

	// the same key the middleware writes and the fulfil check reads, built from the recv packet's own source
	s.hubCtx().KVStore(s.hubApp().GetKey(packetforwardtypes.StoreKey)).Set(
		packetforwardtypes.RefundPacketKey(pkt.SourceChannel, pkt.SourcePort, pkt.Sequence), []byte{1})

	fulfiller := s.hubChain().SenderAccounts[2].SenderAccount.GetAddress()
	s.fundWithOrderDenom(fulfiller, order)

	_, err := s.msgServer().FulfillOrder(s.hubCtx(), &eibctypes.MsgFulfillOrder{
		FulfillerAddress: fulfiller.String(),
		OrderId:          order.Id,
		ExpectedFee:      order.Fee[0].Amount.String(),
	})
	s.Require().NoError(err)

	order, err = s.eibcK().GetDemandOrder(s.hubCtx(), commontypes.Status_PENDING, order.Id)
	s.Require().NoError(err)
	s.Require().True(order.IsFulfilled())
}

// An order for a packet the hub itself sent refunds an account which can repay a fulfiller, so it stays fulfillable.
func (s *eibcSuite) TestNonForwardedOrderStillFulfillableAfterActivation() {
	s.activate()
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

	fulfiller := s.hubChain().SenderAccounts[1].SenderAccount.GetAddress()
	s.fundWithOrderDenom(fulfiller, order)

	_, err = s.msgServer().FulfillOrder(s.hubCtx(), &eibctypes.MsgFulfillOrder{
		FulfillerAddress: fulfiller.String(),
		OrderId:          order.Id,
		ExpectedFee:      order.Fee[0].Amount.String(),
	})
	s.Require().NoError(err)
}

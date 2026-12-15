package ibctesting_test

import (
	"strconv"
	"testing"
	"time"

	"cosmossdk.io/math"
	comettypes "github.com/cometbft/cometbft/abci/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	ibctesting "github.com/cosmos/ibc-go/v8/testing"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
	delayedackkeeper "github.com/dymensionxyz/dymension/v3/x/delayedack/keeper"
	delayedacktypes "github.com/dymensionxyz/dymension/v3/x/delayedack/types"
	forwardtypes "github.com/dymensionxyz/dymension/v3/x/forward/types"
	ibccompletiontypes "github.com/dymensionxyz/dymension/v3/x/ibc_completion/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/stretchr/testify/suite"
)

type eibcForwardSuite struct {
	eibcSuite
}

func TestForwardSuite(t *testing.T) {
	suite.Run(t, new(eibcForwardSuite))
}

func (s *eibcForwardSuite) SetupTest() {
	s.eibcSuite.SetupTest()
}

type mockTransferCompletionHook struct {
	called   bool
	checkBal bool
	s        *ibcTestingSuite
}

func (h *mockTransferCompletionHook) ValidateArg(hookData []byte) error {
	return nil
}

func (h *mockTransferCompletionHook) Run(ctx sdk.Context, fundsSource sdk.AccAddress, budget sdk.Coin, hookData []byte) error {
	h.called = true
	if !h.checkBal {
		return nil
	}
	balance, err := h.s.hubApp().BankKeeper.Balance(ctx, &banktypes.QueryBalanceRequest{
		Address: fundsSource.String(),
		Denom:   budget.Denom,
	})
	h.s.Require().NoError(err)
	// Check that the funds source has at least the budget amount
	h.s.Require().True(balance.Balance.Amount.GTE(budget.Amount), "funds source should have at least the budget amount")
	return nil
}

func (s *eibcForwardSuite) TestFulfillHookIsCalled() {
	dummy := "dummy"
	h := mockTransferCompletionHook{
		s: &s.ibcTestingSuite,
	}
	s.hubApp().DelayedAckKeeper.SetCompletionHooks(
		map[string]delayedackkeeper.CompletionHookInstance{
			dummy: &h,
		},
	)
	s.T().Log("running test forward!")

	hookData := commontypes.CompletionHookCall{
		Name: dummy,
		Data: []byte{},
	}
	bz, err := proto.Marshal(&hookData)
	s.Require().NoError(err)
	s.eibcTransferFulfillment([]eibcTransferFulfillmentTC{
		{
			name:              "forwarding works",
			fulfillerStartBal: "300",
			eibcFee:           "150",
			transferAmt:       "200",
			fulfillHook:       bz,
		},
	})
	s.Require().True(h.called)
}

// TestFinalizedRollappPacketWithCompletionHooks tests that completion hooks run
// even when a rollapp packet arrives already finalized (state finalized before packet processing)
func (s *eibcForwardSuite) TestFinalizedRollappPacketWithCompletionHooks() {
	// Set up mock hook to verify it gets called
	dummy := "dummy"
	h := mockTransferCompletionHook{
		s:        &s.ibcTestingSuite,
		checkBal: true, // verify that funds are available when hook runs
	}
	s.hubApp().DelayedAckKeeper.SetCompletionHooks(
		map[string]delayedackkeeper.CompletionHookInstance{
			dummy: &h,
		},
	)

	// Test with direct memo format
	s.T().Log("Testing rollapp packet that arrives already finalized with direct memo format")

	hookData := commontypes.CompletionHookCall{
		Name: dummy,
		Data: []byte{},
	}
	bz, err := proto.Marshal(&hookData)
	s.Require().NoError(err)

	// Create direct memo with completion hook (no EIBC fee)
	memo, err := ibccompletiontypes.MakeMemo(bz)
	s.Require().NoError(err)

	// Send packet from rollapp
	amount := "100000000"
	ibcRecipient := s.hubChain().SenderAccounts[0].SenderAccount.GetAddress()

	// Send the packet (this creates the packet commitment on rollapp)
	timeoutHeight := clienttypes.NewHeight(100, 110)
	amountInt, _ := math.NewIntFromString(amount)
	coinToSendToB := sdk.NewCoin(sdk.DefaultBondDenom, amountInt)

	msg := types.NewMsgTransfer(
		s.path.EndpointB.ChannelConfig.PortID,
		s.path.EndpointB.ChannelID,
		coinToSendToB,
		s.rollappSender(),
		ibcRecipient.String(),
		timeoutHeight,
		0,
		memo,
	)

	res, err := s.rollappChain().SendMsgs(msg)
	s.Require().NoError(err)

	packet, err := ibctesting.ParsePacketFromEvents(res.GetEvents())
	s.Require().NoError(err)

	// Verify packet commitment exists
	s.Require().True(s.rollappHasPacketCommitment(packet))

	// Progress rollapp and update state
	s.rollappChain().NextBlock()
	rolH := uint64(s.rollappCtx().BlockHeight())
	s.updateRollappState(rolH)

	// Now finalize the rollapp state BEFORE relaying the packet
	// This makes the packet arrive at the hub already finalized
	_, err = s.finalizeRollappState(1, rolH)
	s.Require().NoError(err)

	// Now relay the packet - it should take the fast path (not delayed)
	// because the rollapp state is already finalized
	err = s.path.RelayPacket(packet)
	s.Require().NoError(err)

	// Verify hook was called even though packet was already finalized
	s.Require().True(h.called, "Completion hook should be called for finalized rollapp packet with direct memo")

	// Verify acknowledgement was written
	found := s.hubApp().IBCKeeper.ChannelKeeper.HasPacketAcknowledgement(s.hubCtx(), packet.GetDestPort(), packet.GetDestChannel(), packet.GetSequence())
	s.Require().True(found)

	// Reset for next test
	h.called = false

	// Test with EIBC memo format
	s.T().Log("Testing rollapp packet that arrives already finalized with EIBC memo format")

	// Create EIBC memo with completion hook
	eibcFee := "100"
	eibcMemo := delayedacktypes.CreateMemo(eibcFee, bz)

	// Send another packet with EIBC memo
	msg2 := types.NewMsgTransfer(
		s.path.EndpointB.ChannelConfig.PortID,
		s.path.EndpointB.ChannelID,
		coinToSendToB,
		s.rollappSender(),
		ibcRecipient.String(),
		timeoutHeight,
		0,
		eibcMemo,
	)

	res2, err := s.rollappChain().SendMsgs(msg2)
	s.Require().NoError(err)

	packet2, err := ibctesting.ParsePacketFromEvents(res2.GetEvents())
	s.Require().NoError(err)

	// Verify packet commitment exists
	s.Require().True(s.rollappHasPacketCommitment(packet2))

	// Progress rollapp and update state
	s.rollappChain().NextBlock()
	rolH = uint64(s.rollappCtx().BlockHeight())
	s.updateRollappState(rolH)

	// Finalize rollapp state before relaying
	_, err = s.finalizeRollappState(2, rolH)
	s.Require().NoError(err)

	// Relay the packet
	err = s.path.RelayPacket(packet2)
	s.Require().NoError(err)

	// Verify hook was called for EIBC memo format too
	s.Require().True(h.called, "Completion hook should be called for finalized rollapp packet with EIBC memo")

	// Verify acknowledgement was written
	found = s.hubApp().IBCKeeper.ChannelKeeper.HasPacketAcknowledgement(s.hubCtx(), packet2.GetDestPort(), packet2.GetDestChannel(), packet2.GetSequence())
	s.Require().True(found)
}

type FinalizeFwdTC struct {
	bridgeFee      int64 // percentage
	forwardChannel string
	ibcAmt         string
	expectOK       bool
}

var FinalizeFwdTCOK = FinalizeFwdTC{
	bridgeFee:      1,
	forwardChannel: "channel-0",
	ibcAmt:         "200",
	expectOK:       true,
}

func (s *eibcForwardSuite) TestFinalizeRolToRolOK() {
	tc := FinalizeFwdTCOK
	s.runFinalizeFwdTC(tc)
}

func (s *eibcForwardSuite) TestFinalizeRolToRolWrongChan() {
	tc := FinalizeFwdTCOK
	tc.forwardChannel = "channel-999"
	tc.expectOK = false
	s.runFinalizeFwdTC(tc)
}

func (s *eibcForwardSuite) runFinalizeFwdTC(tc FinalizeFwdTC) {
	p := s.dackK().GetParams(s.hubCtx())
	p.BridgingFee = math.LegacyNewDecWithPrec(tc.bridgeFee, 2) // 1%
	s.dackK().SetParams(s.hubCtx(), p)
	hookPayload := forwardtypes.NewHookForwardToIBC(
		tc.forwardChannel,
		"cosmos1qyqszqgpqyqszqgpqyqszqgpqyqszqgp",
		uint64(time.Now().Add(time.Minute*5).UnixNano()), //nolint:gosec
	)
	err := hookPayload.ValidateBasic()
	s.Require().NoError(err)
	hook, err := forwardtypes.NewHookForwardToIBCCall(hookPayload)
	s.Require().NoError(err)
	hookBz, err := proto.Marshal(hook)
	s.Require().NoError(err)

	ibcRecipient := s.hubChain().SenderAccounts[0].SenderAccount.GetAddress()
	ibcRecipientBalBefore := s.hubApp().BankKeeper.SpendableCoins(s.hubCtx(), ibcRecipient)

	s.rollappChain().NextBlock()
	rolH := uint64(s.rollappCtx().BlockHeight()) //nolint:gosec
	s.updateRollappState(rolH)

	eibcFee := "100" // arbitrary, shouldn't have an effect because we don't fulfil
	memo := delayedacktypes.CreateMemo(eibcFee, hookBz)
	packet := s.transferRollappToHub(s.path, s.rollappSender(), ibcRecipient.String(), tc.ibcAmt, memo, false)
	s.Require().True(s.rollappHasPacketCommitment(packet))

	rolH = uint64(s.rollappCtx().BlockHeight()) //nolint:gosec
	_, err = s.finalizeRollappState(1, rolH)
	s.Require().NoError(err)
	evts := s.finalizeRollappPacketsByAddress(ibcRecipient.String())

	_, err = ibctesting.ParseAckFromEvents(evts.ToABCIEvents())
	s.Require().NoError(err)

	ok, err := parseFwdErrFromEvents(evts.ToABCIEvents())
	s.Require().NoError(err)

	ibcRecipientBalAfter := s.hubApp().BankKeeper.SpendableCoins(s.hubCtx(), ibcRecipient)
	if tc.expectOK {
		s.Require().True(ok)
		// no change, all the funds are used for forwarding!
		s.Require().Equal(ibcRecipientBalBefore, ibcRecipientBalAfter)
	} else {
		s.Require().False(ok)
		// recipient still has funds
		extra, _ := math.NewIntFromString(tc.ibcAmt)
		extra = extra.Sub(s.dackK().BridgingFeeFromAmt(s.hubCtx(), extra))
		ibcDenom := "ibc/C053D637CCA2A2BA030E2C5EE1B28A16F71CCB0E45E8BE52766DC1B241B77878" // found in debugger :/
		extraCoin := sdk.NewCoin(ibcDenom, extra)
		s.Require().Equal(ibcRecipientBalBefore.Add(extraCoin), ibcRecipientBalAfter)
	}
}

// The completion hook spends from the balance of the transfer recipient, who is named by the packet sender.
// If the underlying ibc transfer fails when the packet is finalized, the recipient was never credited, so running
// the hook anyway would spend funds the recipient already had.
func (s *eibcForwardSuite) TestFinalizeFwdHookSkippedOnFailedTransfer() {
	s.Require().NoError(s.hubApp().CircuitBreakerKeeper.DisableList.Set(s.hubCtx(), activation.DoneMarker))
	s.runFinalizeFwdHookOnFailedTransfer(true)
}

// The release is installed on validators one at a time, so until the gate opens the hook must still run on a failed
// transfer, exactly as it did before the fix.
func (s *eibcForwardSuite) TestFinalizeFwdHookRunsOnFailedTransferBeforeActivation() {
	s.runFinalizeFwdHookOnFailedTransfer(false)
}

func (s *eibcForwardSuite) runFinalizeFwdHookOnFailedTransfer(active bool) {
	p := s.dackK().GetParams(s.hubCtx())
	p.BridgingFee = math.LegacyZeroDec()
	s.dackK().SetParams(s.hubCtx(), p)

	hookPayload := forwardtypes.NewHookForwardToIBC(
		"channel-0",
		"cosmos1qyqszqgpqyqszqgpqyqszqgpqyqszqgp",
		uint64(time.Now().Add(time.Minute*5).UnixNano()), //nolint:gosec
	)
	hook, err := forwardtypes.NewHookForwardToIBCCall(hookPayload)
	s.Require().NoError(err)
	hookBz, err := proto.Marshal(hook)
	s.Require().NoError(err)

	amt := math.NewInt(200)
	coin := sdk.NewCoin(sdk.DefaultBondDenom, amt)

	// the hub previously escrowed the coin on its way to the rollapp, so returning it makes the hub unescrow
	escrow := types.GetEscrowAddress(s.path.EndpointA.ChannelConfig.PortID, s.path.EndpointA.ChannelID)
	apptesting.FundAccount(s.hubApp(), s.hubCtx(), escrow, sdk.NewCoins(coin))
	s.hubApp().TransferKeeper.SetTotalEscrowForDenom(s.hubCtx(), coin)

	trace := types.ParseDenomTrace(types.GetPrefixedDenom(
		s.path.EndpointB.ChannelConfig.PortID,
		s.path.EndpointB.ChannelID,
		sdk.DefaultBondDenom,
	))
	s.rollappApp().TransferKeeper.SetDenomTrace(s.rollappCtx(), trace)
	voucher := sdk.NewCoin(trace.IBCDenom(), amt)
	// enough to send the voucher back twice, although only one of them can be paid out
	apptesting.FundAccount(s.rollappApp(), s.rollappCtx(), s.rollappChain().SenderAccount.GetAddress(), sdk.NewCoins(voucher.AddAmount(amt)))

	first := s.hubChain().SenderAccount.GetAddress()
	victim := s.hubChain().SenderAccounts[1].SenderAccount.GetAddress()

	s.rollappChain().NextBlock()
	rolH := uint64(s.rollappCtx().BlockHeight()) //nolint:gosec
	s.updateRollappState(rolH)

	// both packets pass the speculative transfer check done when they arrive, because the escrow is
	// only drained once the first of them is finalized
	eibcFee := "100" // arbitrary, shouldn't have an effect because we don't fulfil
	s.sendVoucherToHub(voucher, first.String(), "")
	s.sendVoucherToHub(voucher, victim.String(), delayedacktypes.CreateMemo(eibcFee, hookBz))

	rolH = uint64(s.rollappCtx().BlockHeight()) //nolint:gosec
	_, err = s.finalizeRollappState(1, rolH)
	s.Require().NoError(err)

	s.finalizeRollappPacketsByAddress(first.String())
	s.Require().True(s.hubApp().BankKeeper.SpendableCoins(s.hubCtx(), escrow).IsZero())

	victimBalBefore := s.hubApp().BankKeeper.SpendableCoins(s.hubCtx(), victim)
	evts := s.finalizeRollappPacketsByAddress(victim.String())

	ack, err := ibctesting.ParseAckFromEvents(evts.ToABCIEvents())
	s.Require().NoError(err)
	s.Require().Contains(string(ack), "error", "the transfer should have failed")

	victimBalAfter := s.hubApp().BankKeeper.SpendableCoins(s.hubCtx(), victim)
	_, fwdErr := parseFwdErrFromEvents(evts.ToABCIEvents())

	if active {
		s.Require().Equal(victimBalBefore, victimBalAfter, "victim must not be charged for a transfer they never received")
		s.Require().ErrorIs(fwdErr, gerrc.ErrNotFound, "completion hook must not run when the transfer failed")
		return
	}

	s.Require().NoError(fwdErr, "before activation the completion hook still runs on a failed transfer")
	s.Require().Equal(
		victimBalBefore.Sub(coin).String(),
		victimBalAfter.String(),
		"before activation the victim is still charged, which is what the fix addresses",
	)
}

// sends a voucher back to the hub, where it is delayed (so no ack is relayed back)
func (s *eibcForwardSuite) sendVoucherToHub(voucher sdk.Coin, receiver string, memo string) {
	msg := types.NewMsgTransfer(
		s.path.EndpointB.ChannelConfig.PortID,
		s.path.EndpointB.ChannelID,
		voucher,
		s.rollappSender(),
		receiver,
		clienttypes.NewHeight(100, 110),
		0,
		memo,
	)
	res, err := s.rollappChain().SendMsgs(msg)
	s.Require().NoError(err)
	packet, err := ibctesting.ParsePacketFromEvents(res.GetEvents())
	s.Require().NoError(err)
	s.Require().Error(s.path.RelayPacket(packet))
}

const (
	ForwardEvtTypeForward = "dymensionxyz.dymension.forward.EventForward"
	ForwardEvtAttrOK      = "ok"
)

func parseFwdErrFromEvents(events []comettypes.Event) (bool, error) {
	for _, ev := range events {
		if ev.Type == ForwardEvtTypeForward {
			for _, attr := range ev.Attributes {
				if attr.Key == ForwardEvtAttrOK {
					ok, err := strconv.ParseBool(attr.Value)
					return ok, err
				}
			}
		}
	}
	return false, gerrc.ErrNotFound
}

type osmosisForwardSuite struct {
	ibcTestingSuite
	path *ibctesting.Path
}

func TestOsmosisForwardSuite(t *testing.T) {
	suite.Run(t, new(osmosisForwardSuite))
}

func (s *osmosisForwardSuite) TestForward() {
	cosmosEndpoint := s.path.EndpointB

	hubIBCKeeper := s.hubChain().App.GetIBCKeeper()

	timeoutHeight := clienttypes.NewHeight(100, 110)
	amount, ok := math.NewIntFromString("10000000000000000000") // 10DYM
	s.Require().True(ok)

	coinToSendToB := sdk.NewCoin("foo", amount)
	apptesting.FundAccount(s.hubApp(), s.cosmosCtx(), s.cosmosChain().SenderAccount.GetAddress(), sdk.NewCoins(coinToSendToB))

	dummy := "dummy"
	h := mockTransferCompletionHook{
		s: &s.ibcTestingSuite,
	}
	s.hubApp().DelayedAckKeeper.SetCompletionHooks(
		map[string]delayedackkeeper.CompletionHookInstance{
			dummy: &h,
		},
	)
	s.T().Log("running test forward!")

	hookData := commontypes.CompletionHookCall{
		Name: dummy,
		Data: []byte{},
	}
	bz, err := proto.Marshal(&hookData)
	s.Require().NoError(err)

	memo, err := ibccompletiontypes.MakeMemo(bz)
	s.Require().NoError(err)
	msg := types.NewMsgTransfer(
		cosmosEndpoint.ChannelConfig.PortID,
		cosmosEndpoint.ChannelID,
		coinToSendToB,
		s.cosmosChain().SenderAccount.GetAddress().String(),
		s.hubChain().SenderAccount.GetAddress().String(),
		timeoutHeight,
		0,
		memo,
	)
	res, err := s.cosmosChain().SendMsgs(msg)
	s.Require().NoError(err) // message committed

	packet, err := ibctesting.ParsePacketFromEvents(res.GetEvents())
	s.Require().NoError(err)

	err = s.path.RelayPacket(packet)
	s.Require().NoError(err) // relay committed

	found := hubIBCKeeper.ChannelKeeper.HasPacketAcknowledgement(s.hubCtx(), packet.GetDestPort(), packet.GetDestChannel(), packet.GetSequence())
	s.Require().True(found)

	s.Require().True(h.called)
}

func (s *osmosisForwardSuite) SetupTest() {
	s.ibcTestingSuite.SetupTest()
	s.hubApp().LightClientKeeper.SetEnabled(false)

	s.hubApp().BankKeeper.SetDenomMetaData(s.hubCtx(), banktypes.Metadata{
		Base: sdk.DefaultBondDenom,
	})

	s.path = s.newTransferPath(s.hubChain(), s.cosmosChain())
	s.coordinator.Setup(s.path)
}

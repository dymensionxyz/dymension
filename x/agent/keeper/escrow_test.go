package keeper_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	stdmath "math"
	"strings"
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/suite"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

const (
	spendDenom    = "adym"
	windowLimit   = 1000
	windowLen     = 10
	deadlineSlack = 5
)

// EscrowTestSuite runs against the real app (bank keeper, module account) but
// swaps in a fakeVerifier by building a second agent keeper over the same
// store, since a valid GCP attestation token cannot be produced locally.
type EscrowTestSuite struct {
	apptesting.KeeperTestHelper

	k         *keeper.Keeper
	msgServer types.MsgServer
	verifier  *fakeVerifier
}

func TestEscrowTestSuite(t *testing.T) {
	suite.Run(t, new(EscrowTestSuite))
}

func (s *EscrowTestSuite) SetupTest() {
	s.App = apptesting.Setup(s.T())
	s.Ctx = s.App.NewContext(false)
	s.verifier = &fakeVerifier{}
	key := s.App.GetKVStoreKeys()[types.StoreKey]
	s.k = keeper.NewKeeper(
		s.App.AppCodec(),
		runtime.NewKVStoreService(key),
		s.verifier,
		s.App.BankKeeper,
		authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	)
	s.msgServer = keeper.NewMsgServerImpl(*s.k)
}

func (s *EscrowTestSuite) registerAgent(id string) sdk.AccAddress {
	_, _, owner := testdata.KeyTestPubAddr()
	fee, err := s.k.AgentRegistrationFee(s.Ctx)
	s.Require().NoError(err)
	s.FundAcc(owner, sdk.NewCoins(fee))
	_, err = s.msgServer.RegisterAgent(s.Ctx, types.NewMsgRegisterAgent(owner.String(), id, validPolicyT(s.T(), "q")))
	s.Require().NoError(err)
	return owner
}

// spendingAgent registers an agent and enables its spend policy.
func (s *EscrowTestSuite) spendingAgent(id string) sdk.AccAddress {
	owner := s.registerAgent(id)
	_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx,
		types.NewMsgUpdateAgentSpendPolicy(owner.String(), id, spendDenom, math.NewInt(windowLimit), windowLen))
	s.Require().NoError(err)
	return owner
}

func (s *EscrowTestSuite) fundEscrow(id string, amt int64) {
	_, _, funder := testdata.KeyTestPubAddr()
	coins := sdk.NewCoins(sdk.NewCoin(spendDenom, math.NewInt(amt)))
	s.FundAcc(funder, coins)
	_, err := s.msgServer.FundAgentEscrow(s.Ctx, types.NewMsgFundAgentEscrow(funder.String(), id, coins))
	s.Require().NoError(err)
}

// transferMsg builds a transfer whose token equals the nonce the handler
// derives, so the fake verifier accepts it. Its deadline is a few blocks past
// the current height, as an enclave observing the tip would sign it.
func (s *EscrowTestSuite) transferMsg(id string, recipient sdk.AccAddress, amt int64, seq uint64) *types.MsgSubmitAttestedTransfer {
	_, _, sub := testdata.KeyTestPubAddr()
	msg := &types.MsgSubmitAttestedTransfer{
		Submitter:      sub.String(),
		AgentId:        id,
		Recipient:      recipient.String(),
		Amount:         math.NewInt(amt),
		Memo:           []byte("m"),
		DeadlineHeight: uint64(s.Ctx.BlockHeight()) + deadlineSlack, //nolint:gosec // test height is never negative
	}
	s.signTransfer(msg, seq)
	return msg
}

// signTransfer re-mints msg's token over its current fields, as the enclave
// would.
func (s *EscrowTestSuite) signTransfer(msg *types.MsgSubmitAttestedTransfer, seq uint64) {
	payload := types.AttestedTransferBytes(msg.Recipient, spendDenom, msg.Amount, msg.DeadlineHeight, msg.Memo)
	msg.Token = types.TransferNonce(msg.AgentId, payload, seq)
}

func (s *EscrowTestSuite) moduleBalance() math.Int {
	return s.App.BankKeeper.GetBalance(s.Ctx, authtypes.NewModuleAddress(types.ModuleName), spendDenom).Amount
}

func (s *EscrowTestSuite) TestFundTransfer_HappyPath() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)

	s.Require().Equal(math.NewInt(500), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	s.Require().Equal(math.NewInt(500), s.moduleBalance())

	_, _, recipient := testdata.KeyTestPubAddr()
	s.Ctx = s.Ctx.WithBlockHeight(s.Ctx.BlockHeight() + 7)
	res, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 200, 0))
	s.Require().NoError(err)
	s.Require().Equal(uint64(0), res.Seq)

	// recipient credited exactly; ledger and module account both debited
	s.Require().Equal(math.NewInt(200), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
	s.Require().Equal(math.NewInt(300), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	s.Require().Equal(math.NewInt(300), s.moduleBalance())

	// transfer is in the action log with the nonce-committed payload
	entry, found := s.k.GetActionLogEntry(s.Ctx, "a1", 0)
	s.Require().True(found)
	s.Require().Equal(types.AttestedTransferBytes(recipient.String(), spendDenom, math.NewInt(200), uint64(s.Ctx.BlockHeight())+deadlineSlack, []byte("m")), entry.Payload) //nolint:gosec // test height is never negative

	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(1), agent.ActionSeq)
	s.Require().Equal(s.Ctx.BlockHeight(), agent.LastActionHeight)
	s.Require().Equal(math.NewInt(200), agent.SpendWindowSpent)
}

func (s *EscrowTestSuite) TestTransfer_RevokedPolicyRejected() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)

	agent, found := s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	fp, err := types.PolicyFingerprint(agent.Policy)
	s.Require().NoError(err)
	s.Require().NoError(s.k.SetRevoked(s.Ctx, fp))

	_, _, recipient := testdata.KeyTestPubAddr()
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 200, 0))
	s.Require().ErrorContains(err, "policy revoked")
	s.Require().Equal(math.ZeroInt(), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
	s.Require().Equal(math.NewInt(500), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))

	agent, found = s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	s.Require().Zero(agent.ActionSeq)
}

func (s *EscrowTestSuite) TestTransfer_ExceedsWindowCap_NothingChanges() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 5000)
	_, _, recipient := testdata.KeyTestPubAddr()

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, windowLimit+1, 0))
	s.Require().ErrorIs(err, types.ErrSpendBudgetExceeded)

	s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).IsZero())
	s.Require().Equal(math.NewInt(5000), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	s.Require().Equal(math.NewInt(5000), s.moduleBalance())
	_, found := s.k.GetActionLogEntry(s.Ctx, "a1", 0)
	s.Require().False(found)
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(0), agent.ActionSeq)
}

func (s *EscrowTestSuite) TestTransfer_WindowRollsOver() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 5000)
	_, _, recipient := testdata.KeyTestPubAddr()

	// exhaust the window's budget mid-bucket
	s.Ctx = s.Ctx.WithBlockHeight(15)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, windowLimit, 0))
	s.Require().NoError(err)

	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 1, 1))
	s.Require().ErrorIs(err, types.ErrSpendBudgetExceeded)

	// same bucket (heights 10..19): still exhausted
	s.Ctx = s.Ctx.WithBlockHeight(19)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 1, 1))
	s.Require().ErrorIs(err, types.ErrSpendBudgetExceeded)

	// next bucket: full budget available again
	s.Ctx = s.Ctx.WithBlockHeight(20)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, windowLimit, 1))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(2*windowLimit), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
}

func (s *EscrowTestSuite) TestTransfer_NonceBindsRecipientAndAmount() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	// token minted for a different recipient
	msg := s.transferMsg("a1", recipient, 100, 0)
	_, _, other := testdata.KeyTestPubAddr()
	msg.Recipient = other.String()
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "verify attestation")

	// token minted for a different amount
	msg = s.transferMsg("a1", recipient, 100, 0)
	msg.Amount = math.NewInt(400)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "verify attestation")

	s.Require().Equal(math.NewInt(500), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
}

// TestCrossDomainReplayRejected pins the nonce domain separation: a token
// minted for a pending transfer cannot be replayed as a plain action at the
// same seq (which would advance the counter and kill the enclave-authorized
// payment), and vice versa.
func (s *EscrowTestSuite) TestCrossDomainReplayRejected() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	// observer copies a pending transfer's payload+token and submits it as an action
	transfer := s.transferMsg("a1", recipient, 100, 0)
	payload := types.AttestedTransferBytes(recipient.String(), spendDenom, transfer.Amount, transfer.DeadlineHeight, transfer.Memo)
	_, err := s.msgServer.SubmitAttestedAction(s.Ctx, &types.MsgSubmitAttestedAction{
		Submitter: transfer.Submitter,
		AgentId:   "a1",
		Payload:   payload,
		Token:     transfer.Token,
	})
	s.Require().ErrorContains(err, "verify attestation")

	// seq unchanged: the original transfer still goes through
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, transfer)
	s.Require().NoError(err)

	// and an action token cannot authorize a transfer of the same payload
	actionToken := types.ActionNonce("a1", payload, 1)
	transfer2 := s.transferMsg("a1", recipient, 100, 1)
	transfer2.Token = actionToken
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, transfer2)
	s.Require().ErrorContains(err, "verify attestation")
}

func (s *EscrowTestSuite) TestTransfer_PayloadTooLarge() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)

	msg := s.transferMsg("a1", recipient, 100, 0)
	msg.Memo = make([]byte, params.MaxActionBytes) // payload = memo + transfer fields > max
	s.signTransfer(msg, 0)

	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "max action bytes")

	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(0), agent.ActionSeq)
}

// TestTransfer_PayloadCapExcludesDeadline pins that adding the deadline kept
// the memo capacity transfers had before: a transfer whose pre-deadline
// payload is exactly MaxActionBytes settles, and one more memo byte fails.
func (s *EscrowTestSuite) TestTransfer_PayloadCapExcludesDeadline() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()
	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)

	msg := s.transferMsg("a1", recipient, 100, 0)
	fields := len(msg.Recipient) + len(spendDenom) + len(msg.Amount.String()) + 3 // three NUL separators
	maxMemo := int(params.MaxActionBytes) - fields                                //nolint:gosec // default cap fits in int

	msg.Memo = make([]byte, maxMemo+1)
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "max action bytes")
	s.requireNoTransferEffects("a1", 500, recipient)

	msg.Memo = make([]byte, maxMemo)
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(100), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
}

// legacyTransferNonce is the transfer nonce as derived before deadlines:
// domain 0x02 over recipient ‖ 0x00 ‖ denom ‖ 0x00 ‖ amount ‖ 0x00 ‖ memo.
// It is spelled out here because the production code no longer has it.
func legacyTransferNonce(agentID, recipient, denom string, amount math.Int, memo []byte, seq uint64) string {
	payload := []byte(recipient + "\x00" + denom + "\x00" + amount.String() + "\x00")
	payload = append(payload, memo...)
	payloadHash := sha256.Sum256(payload)
	buf := append([]byte(agentID), payloadHash[:]...)
	buf = binary.BigEndian.AppendUint64(buf, seq)
	buf = append(buf, 0x02)
	hash := sha256.Sum256(buf)
	return hex.EncodeToString(hash[:])
}

// TestTransfer_LegacyTokenRejected pins the signing-format boundary. A legacy
// signer authorized a memo whose first eight bytes happen to encode an
// in-range height. Read in the new layout, that is the same byte string as a
// deadline-bearing payload, but the legacy token must not verify for it.
func (s *EscrowTestSuite) TestTransfer_LegacyTokenRejected() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	msg := s.transferMsg("a1", recipient, 100, 0)
	legacyMemo := binary.BigEndian.AppendUint64(nil, msg.DeadlineHeight)
	legacyMemo = append(legacyMemo, msg.Memo...)
	s.Require().Equal(legacyMemo[types.TransferDeadlineBytes:], msg.Memo)
	s.Require().Equal(
		types.AttestedTransferBytes(msg.Recipient, spendDenom, msg.Amount, msg.DeadlineHeight, msg.Memo),
		[]byte(msg.Recipient+"\x00"+spendDenom+"\x00"+msg.Amount.String()+"\x00"+string(legacyMemo)),
	)

	newToken := msg.Token
	msg.Token = legacyTransferNonce("a1", msg.Recipient, spendDenom, msg.Amount, legacyMemo, 0)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "verify attestation")
	s.requireNoTransferEffects("a1", 500, recipient)

	msg.Token = newToken
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)
}

func (s *EscrowTestSuite) TestTransfer_ReplayRejected() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	msg := s.transferMsg("a1", recipient, 100, 0)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)

	// same (transfer, token) again: seq advanced, nonce differs, verifier rejects
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorContains(err, "verify attestation")
	s.Require().Equal(math.NewInt(100), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
}

func (s *EscrowTestSuite) TestTransfer_InsufficientEscrow_NoPartialPayout() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 50)
	_, _, recipient := testdata.KeyTestPubAddr()

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 80, 0))
	s.Require().ErrorIs(err, types.ErrInsufficientEscrow)

	s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).IsZero())
	s.Require().Equal(math.NewInt(50), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(0), agent.ActionSeq)
}

func (s *EscrowTestSuite) TestTransfer_SpendingDisabled() {
	s.registerAgent("a1") // no spend policy
	_, _, recipient := testdata.KeyTestPubAddr()

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 1, 0))
	s.Require().ErrorIs(err, types.ErrSpendingDisabled)

	// the same agent can still submit plain attested actions
	res, err := s.msgServer.SubmitAttestedAction(s.Ctx, validMsg(s.T(), "a1", []byte("p"), 0))
	s.Require().NoError(err)
	s.Require().Equal(uint64(0), res.Seq)
}

func (s *EscrowTestSuite) TestTransfer_SharesActionLogWithActions() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	_, err := s.msgServer.SubmitAttestedAction(s.Ctx, validMsg(s.T(), "a1", []byte("p0"), 0))
	s.Require().NoError(err)

	res, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 100, 1))
	s.Require().NoError(err)
	s.Require().Equal(uint64(1), res.Seq)

	_, err = s.msgServer.SubmitAttestedAction(s.Ctx, validMsg(s.T(), "a1", []byte("p2"), 2))
	s.Require().NoError(err)

	for seq := uint64(0); seq < 3; seq++ {
		_, found := s.k.GetActionLogEntry(s.Ctx, "a1", seq)
		s.Require().True(found, "seq %d", seq)
	}
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(3), agent.ActionSeq)
}

func (s *EscrowTestSuite) TestFund_UnknownAgentRejected() {
	_, _, funder := testdata.KeyTestPubAddr()
	coins := sdk.NewCoins(sdk.NewCoin(spendDenom, math.NewInt(10)))
	s.FundAcc(funder, coins)

	_, err := s.msgServer.FundAgentEscrow(s.Ctx, types.NewMsgFundAgentEscrow(funder.String(), "ghost", coins))
	s.Require().ErrorIs(err, types.ErrAgentNotFound)
}

func (s *EscrowTestSuite) TestWithdraw_OwnerOnlyAndNoUnderflow() {
	owner := s.spendingAgent("a1")
	s.fundEscrow("a1", 300)
	coins := func(amt int64) sdk.Coins { return sdk.NewCoins(sdk.NewCoin(spendDenom, math.NewInt(amt))) }

	// non-owner rejected
	_, _, other := testdata.KeyTestPubAddr()
	_, err := s.msgServer.WithdrawAgentEscrow(s.Ctx, types.NewMsgWithdrawAgentEscrow(other.String(), "a1", coins(100)))
	s.Require().ErrorIs(err, types.ErrUnauthorized)

	// underflow rejected
	_, err = s.msgServer.WithdrawAgentEscrow(s.Ctx, types.NewMsgWithdrawAgentEscrow(owner.String(), "a1", coins(301)))
	s.Require().ErrorIs(err, types.ErrInsufficientEscrow)

	// owner withdraws
	before := s.App.BankKeeper.GetBalance(s.Ctx, owner, spendDenom).Amount
	_, err = s.msgServer.WithdrawAgentEscrow(s.Ctx, types.NewMsgWithdrawAgentEscrow(owner.String(), "a1", coins(300)))
	s.Require().NoError(err)
	s.Require().Equal(before.AddRaw(300), s.App.BankKeeper.GetBalance(s.Ctx, owner, spendDenom).Amount)
	s.Require().True(s.k.GetEscrowBalance(s.Ctx, "a1").IsZero())
	s.Require().True(s.moduleBalance().IsZero())
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_OwnerOnly() {
	s.spendingAgent("a1")

	_, _, other := testdata.KeyTestPubAddr()
	_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx,
		types.NewMsgUpdateAgentSpendPolicy(other.String(), "a1", spendDenom, math.NewInt(1), 1))
	s.Require().ErrorIs(err, types.ErrUnauthorized)
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_RecipientAllowlistPersistedQueriedAndEmitted() {
	owner := s.registerAgent("a1")
	_, _, recipient := testdata.KeyTestPubAddr()
	msg := types.NewMsgUpdateAgentSpendPolicy(owner.String(), "a1", spendDenom, math.NewInt(windowLimit), windowLen)
	msg.RecipientAllowlist = []string{recipient.String()}

	_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx, msg)
	s.Require().NoError(err)

	agent, found := s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	s.Require().Equal(msg.RecipientAllowlist, agent.SpendRecipientAllowlist)
	query, err := s.k.Agent(s.Ctx, &types.QueryAgentRequest{AgentId: "a1"})
	s.Require().NoError(err)
	s.Require().Equal(msg.RecipientAllowlist, query.Agent.SpendRecipientAllowlist)

	events := s.Ctx.EventManager().Events()
	s.Require().NotEmpty(events)
	last := events[len(events)-1]
	s.Require().Equal("dymensionxyz.dymension.agent.EventUpdateAgentSpendPolicy", last.Type)
	foundAllowlist := false
	for _, attr := range last.Attributes {
		if attr.Key == "recipient_allowlist" && attr.Value == `["`+recipient.String()+`"]` {
			foundAllowlist = true
		}
	}
	s.Require().True(foundAllowlist)
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_RecipientAllowlistAboveMaxRejected() {
	owner := s.registerAgent("a1")
	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.SpendRecipientAllowlistMax = 1
	s.Require().NoError(s.k.SetParams(s.Ctx, params))
	_, _, first := testdata.KeyTestPubAddr()
	_, _, second := testdata.KeyTestPubAddr()
	msg := types.NewMsgUpdateAgentSpendPolicy(owner.String(), "a1", spendDenom, math.NewInt(windowLimit), windowLen)
	msg.RecipientAllowlist = []string{first.String(), second.String()}

	_, err = s.msgServer.UpdateAgentSpendPolicy(s.Ctx, msg)
	s.Require().Error(err)
	agent, found := s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	s.Require().Empty(agent.SpendRecipientAllowlist)
}

func (s *EscrowTestSuite) TestMigrate1to2_DefaultsVersion2Params() {
	params := types.DefaultParams()
	params.ValidationRequestFee = sdk.Coin{}
	params.ValidationTagMaxBytes = 0
	params.ValidationUriMaxBytes = 0
	params.SpendRecipientAllowlistMax = 0
	s.Require().NoError(s.k.SetParams(s.Ctx, params))

	migrator := keeper.NewMigrator(*s.k)
	s.Require().NoError(migrator.Migrate1to2(s.Ctx))

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(types.DefaultParams().ValidationRequestFee, params.ValidationRequestFee)
	s.Require().Equal(uint64(types.DefaultValidationTagMaxBytes), params.ValidationTagMaxBytes)
	s.Require().Equal(uint64(types.DefaultValidationUriMaxBytes), params.ValidationUriMaxBytes)
	s.Require().Equal(uint64(types.DefaultSpendRecipientAllowlistMax), params.SpendRecipientAllowlistMax)
}

func (s *EscrowTestSuite) TestMigrate2to3_DefaultsValidationResponseCap() {
	params := types.DefaultParams()
	params.ValidationMaxResponsesPerRequest = 0
	s.Require().NoError(s.k.SetParams(s.Ctx, params))

	migrator := keeper.NewMigrator(*s.k)
	s.Require().NoError(migrator.Migrate2to3(s.Ctx))

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(uint64(8), params.ValidationMaxResponsesPerRequest)
}

func (s *EscrowTestSuite) TestMigrate3to4_BackfillsLastActionHeight() {
	s.registerAgent("a1")
	s.registerAgent("a2")
	for _, id := range []string{"a1", "a2"} {
		agent, _ := s.k.GetAgent(s.Ctx, id)
		agent.LastActionHeight = 0
		s.Require().NoError(s.k.SetAgent(s.Ctx, agent))
	}
	s.Ctx = s.Ctx.WithBlockHeight(s.Ctx.BlockHeight() + 500)

	s.Require().NoError(keeper.NewMigrator(*s.k).Migrate3to4(s.Ctx))

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Zero(params.AgentLivenessWindowBlocks)
	for _, id := range []string{"a1", "a2"} {
		agent, _ := s.k.GetAgent(s.Ctx, id)
		s.Require().Equal(s.Ctx.BlockHeight(), agent.LastActionHeight)
		s.Require().True(s.k.IsAgentFresh(s.Ctx, id))
	}
}

func (s *EscrowTestSuite) TestMigrate4to5_DefaultsTransferDeadlineHorizon() {
	params := types.DefaultParams()
	params.MaxTransferDeadlineHorizonBlocks = 0
	s.Require().NoError(s.k.SetParams(s.Ctx, params))

	migrator := keeper.NewMigrator(*s.k)
	s.Require().NoError(migrator.Migrate4to5(s.Ctx))

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(uint64(7200), params.MaxTransferDeadlineHorizonBlocks)
}

// requireNoTransferEffects asserts a rejected transfer left escrow, the spend
// window and the action sequence untouched.
func (s *EscrowTestSuite) requireNoTransferEffects(id string, escrow int64, recipient sdk.AccAddress) {
	s.Require().Equal(math.NewInt(escrow), s.k.GetEscrowBalance(s.Ctx, id).AmountOf(spendDenom))
	s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).IsZero())
	agent, _ := s.k.GetAgent(s.Ctx, id)
	s.Require().Equal(uint64(0), agent.ActionSeq)
	s.Require().True(agent.SpendWindowSpent.IsZero())
}

func (s *EscrowTestSuite) TestTransfer_DeadlinePassed() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	// a validly signed token held past its deadline
	msg := s.transferMsg("a1", recipient, 100, 0)
	s.Ctx = s.Ctx.WithBlockHeight(int64(msg.DeadlineHeight) + 1) //nolint:gosec // small test height

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorIs(err, types.ErrTransferDeadlinePassed)
	s.requireNoTransferEffects("a1", 500, recipient)
}

func (s *EscrowTestSuite) TestTransfer_DeadlineAtCurrentHeightSettles() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	msg := s.transferMsg("a1", recipient, 100, 0)
	s.Ctx = s.Ctx.WithBlockHeight(int64(msg.DeadlineHeight)) //nolint:gosec // small test height

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(100), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
}

func (s *EscrowTestSuite) TestTransfer_DeadlineHorizon() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()
	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	horizonEnd := uint64(s.Ctx.BlockHeight()) + params.MaxTransferDeadlineHorizonBlocks //nolint:gosec // test height is never negative

	// one block past the horizon is rejected even though the enclave signed it
	msg := s.transferMsg("a1", recipient, 100, 0)
	msg.DeadlineHeight = horizonEnd + 1
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorIs(err, types.ErrTransferDeadlineTooFar)
	s.requireNoTransferEffects("a1", 500, recipient)

	// exactly at the horizon settles
	msg.DeadlineHeight = horizonEnd
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)
}

// TestTransfer_MaxHorizonDoesNotOverflow pins that a MaxUint64 horizon, which
// Params.Validate accepts, still lets in-window transfers settle at a positive
// height while expired deadlines stay rejected.
func (s *EscrowTestSuite) TestTransfer_MaxHorizonDoesNotOverflow() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()
	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.MaxTransferDeadlineHorizonBlocks = stdmath.MaxUint64
	s.Require().NoError(s.k.SetParams(s.Ctx, params))
	s.Ctx = s.Ctx.WithBlockHeight(100)

	msg := s.transferMsg("a1", recipient, 100, 0)
	msg.DeadlineHeight = 99
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorIs(err, types.ErrTransferDeadlinePassed)
	s.requireNoTransferEffects("a1", 500, recipient)

	msg.DeadlineHeight = 100
	s.signTransfer(msg, 0)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(100), s.App.BankKeeper.GetBalance(s.Ctx, recipient, spendDenom).Amount)
}

// TestTransfer_NonceBindsDeadline pins that the submitter cannot alter the
// enclave-signed deadline: any other deadline_height re-derives a different
// nonce.
func (s *EscrowTestSuite) TestTransfer_NonceBindsDeadline() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()

	for _, delta := range []int64{-1, 1} {
		msg := s.transferMsg("a1", recipient, 100, 0)
		msg.DeadlineHeight = uint64(int64(msg.DeadlineHeight) + delta) //nolint:gosec // small test height
		_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
		s.Require().ErrorContains(err, "verify attestation")
	}
	s.requireNoTransferEffects("a1", 500, recipient)
}

func (s *EscrowTestSuite) TestTransfer_RecipientAllowlist() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, allowed := testdata.KeyTestPubAddr()
	_, _, denied := testdata.KeyTestPubAddr()
	agent, found := s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	agent.SpendRecipientAllowlist = []string{allowed.String()}
	s.Require().NoError(s.k.SetAgent(s.Ctx, agent))

	eventsBefore := len(s.Ctx.EventManager().Events())
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", denied, 100, 0))
	s.Require().ErrorIs(err, types.ErrRecipientNotAllowed)
	s.Require().Equal(eventsBefore, len(s.Ctx.EventManager().Events()))
	s.Require().Equal(math.NewInt(500), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, denied, spendDenom).IsZero())
	_, found = s.k.GetActionLogEntry(s.Ctx, "a1", 0)
	s.Require().False(found)
	agent, found = s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(found)
	s.Require().Zero(agent.ActionSeq)
	s.Require().True(agent.SpendWindowSpent.IsZero())
	s.Require().Zero(s.verifier.calls)

	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", allowed, 100, 0))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(100), s.App.BankKeeper.GetBalance(s.Ctx, allowed, spendDenom).Amount)
}

// TestEscrowSolvencyInvariant exercises the invariant across the full
// lifecycle: fund, transfer, withdraw.
func (s *EscrowTestSuite) TestEscrowSolvencyInvariant() {
	inv := keeper.AllInvariants(*s.k)
	check := func() {
		s.T().Helper()
		msg, broken := inv(s.Ctx)
		s.Require().False(broken, msg)
	}

	check()
	owner := s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	check()

	_, _, recipient := testdata.KeyTestPubAddr()
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 200, 0))
	s.Require().NoError(err)
	check()

	_, err = s.msgServer.WithdrawAgentEscrow(s.Ctx,
		types.NewMsgWithdrawAgentEscrow(owner.String(), "a1", sdk.NewCoins(sdk.NewCoin(spendDenom, math.NewInt(300)))))
	s.Require().NoError(err)
	check()
}

func (s *EscrowTestSuite) TestEscrowBalanceQuery() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 500)
	_, _, recipient := testdata.KeyTestPubAddr()
	s.Ctx = s.Ctx.WithBlockHeight(15)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 200, 0))
	s.Require().NoError(err)

	res, err := s.k.EscrowBalance(s.Ctx, &types.QueryEscrowBalanceRequest{AgentId: "a1"})
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(300), res.Balance.AmountOf(spendDenom))
	s.Require().Equal(math.NewInt(windowLimit-200), res.RemainingWindowBudget)

	// next window: full budget again
	s.Ctx = s.Ctx.WithBlockHeight(20)
	res, err = s.k.EscrowBalance(s.Ctx, &types.QueryEscrowBalanceRequest{AgentId: "a1"})
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(windowLimit), res.RemainingWindowBudget)
}

// cappedAgent registers a funded agent whose allowlist is recipients and whose
// per-recipient window cap is perRecipient.
func (s *EscrowTestSuite) cappedAgent(id string, perRecipient int64, recipients ...sdk.AccAddress) sdk.AccAddress {
	owner := s.registerAgent(id)
	s.Require().NoError(s.updateCappedPolicy(owner, id, perRecipient, recipients...))
	s.fundEscrow(id, 10*windowLimit)
	return owner
}

func (s *EscrowTestSuite) updateCappedPolicy(owner sdk.AccAddress, id string, perRecipient int64, recipients ...sdk.AccAddress) error {
	msg := types.NewMsgUpdateAgentSpendPolicy(owner.String(), id, spendDenom, math.NewInt(windowLimit), windowLen)
	msg.SpendLimitPerRecipientPerWindow = math.NewInt(perRecipient)
	for _, r := range recipients {
		msg.RecipientAllowlist = append(msg.RecipientAllowlist, r.String())
	}
	_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx, msg)
	return err
}

func (s *EscrowTestSuite) balance(addr sdk.AccAddress) math.Int {
	return s.App.BankKeeper.GetBalance(s.Ctx, addr, spendDenom).Amount
}

func (s *EscrowTestSuite) TestTransfer_RecipientCapIsolatesRecipients() {
	_, _, capped := testdata.KeyTestPubAddr()
	_, _, other := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 400, capped, other)

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", capped, 300, 0))
	s.Require().NoError(err)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", capped, 100, 1))
	s.Require().NoError(err)

	// the aggregate budget (600 left) would allow it; the recipient cap does not
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().True(agent.SpendAllows(uint64(s.Ctx.BlockHeight()), math.NewInt(1)))
	escrowBefore := s.k.GetEscrowBalance(s.Ctx, "a1")
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", capped, 1, 2))
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)
	s.Require().Equal(math.NewInt(400), s.balance(capped))
	s.Require().Equal(escrowBefore, s.k.GetEscrowBalance(s.Ctx, "a1"))
	agent, _ = s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(2), agent.ActionSeq)
	s.Require().Equal(math.NewInt(400), agent.SpendWindowSpent)

	// another allowlisted recipient still has its full share
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", other, 400, 2))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(400), s.balance(other))
}

func (s *EscrowTestSuite) TestTransfer_RecipientCapSharedAcrossAddressEncodings() {
	_, _, recipient := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 400, recipient)

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 400, 0))
	s.Require().NoError(err)

	upper := strings.ToUpper(recipient.String())
	msg := s.transferMsg("a1", recipient, 1, 1)
	msg.Recipient = upper
	s.signTransfer(msg, 1)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, msg)
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)
}

func (s *EscrowTestSuite) TestTransfer_RecipientCapDoesNotReplaceAggregateBudget() {
	_, _, first := testdata.KeyTestPubAddr()
	_, _, second := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 600, first, second)

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", first, 600, 0))
	s.Require().NoError(err)
	// second is within its own cap (500 <= 600) but only 400 aggregate remains
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", second, 500, 1))
	s.Require().ErrorIs(err, types.ErrSpendBudgetExceeded)
	s.Require().True(s.balance(second).IsZero())
}

func (s *EscrowTestSuite) TestTransfer_RecipientCapResetsWithSpendBucket() {
	_, _, recipient := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 400, recipient)

	s.Ctx = s.Ctx.WithBlockHeight(15)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 400, 0))
	s.Require().NoError(err)

	// same bucket (heights 10..19): still capped
	s.Ctx = s.Ctx.WithBlockHeight(19)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 1, 1))
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)

	// bucket B+window: the full per-recipient limit is available again
	s.Ctx = s.Ctx.WithBlockHeight(25)
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 400, 1))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(800), s.balance(recipient))
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_RecipientCapValidation() {
	_, _, recipient := testdata.KeyTestPubAddr()
	owner := s.registerAgent("a1")

	err := s.updateCappedPolicy(owner, "a1", 400)
	s.Require().ErrorIs(err, types.ErrInvalidSpendPolicy, "cap without allowlist")
	err = s.updateCappedPolicy(owner, "a1", windowLimit+1, recipient)
	s.Require().ErrorIs(err, types.ErrInvalidSpendPolicy, "cap above aggregate limit")
	err = s.updateCappedPolicy(owner, "a1", -1, recipient)
	s.Require().ErrorIs(err, types.ErrInvalidSpendPolicy, "negative cap")

	s.Require().NoError(s.updateCappedPolicy(owner, "a1", windowLimit, recipient))
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(math.NewInt(windowLimit), agent.SpendLimitPerRecipientPerWindow)
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_DisablingRecipientCapStopsEnforcement() {
	_, _, recipient := testdata.KeyTestPubAddr()
	owner := s.cappedAgent("a1", 400, recipient)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 400, 0))
	s.Require().NoError(err)

	s.Require().NoError(s.updateCappedPolicy(owner, "a1", 0, recipient))
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, windowLimit, 1))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(400+windowLimit), s.balance(recipient))
	s.Require().Empty(keeper.ExportGenesis(s.Ctx, s.k).RecipientSpends)
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_RemovingRecipientDropsItsWindow() {
	_, _, removed := testdata.KeyTestPubAddr()
	_, _, kept := testdata.KeyTestPubAddr()
	owner := s.cappedAgent("a1", 400, removed, kept)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", removed, 400, 0))
	s.Require().NoError(err)

	s.Require().NoError(s.updateCappedPolicy(owner, "a1", 400, kept))
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", removed, 1, 1))
	s.Require().ErrorIs(err, types.ErrRecipientNotAllowed)
	s.Require().Empty(keeper.ExportGenesis(s.Ctx, s.k).RecipientSpends)

	// re-adding the recipient starts it on a fresh window, like the aggregate
	s.Require().NoError(s.updateCappedPolicy(owner, "a1", 400, removed, kept))
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", removed, 400, 1))
	s.Require().NoError(err)
}

func (s *EscrowTestSuite) TestRecipientSpendInvariant() {
	inv := keeper.InvariantRecipientSpendWithinLimit(*s.k)
	_, _, recipient := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 400, recipient)
	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", recipient, 400, 0))
	s.Require().NoError(err)
	msg, broken := keeper.AllInvariants(*s.k)(s.Ctx)
	s.Require().False(broken, msg)

	// a cap below a recorded total is a state the runtime never writes
	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	agent.SpendLimitPerRecipientPerWindow = math.NewInt(399)
	s.Require().NoError(s.k.SetAgent(s.Ctx, agent))
	s.Require().Error(inv(s.Ctx))
}

// Agent ids are arbitrary strings. "café" and "cafè" differ only in the last
// byte of a multi-byte rune, which a raw non-terminal StringKey would drop.
func (s *EscrowTestSuite) TestRecipientSpend_IsolatedAcrossUnicodeAgentIDs() {
	_, _, recipient := testdata.KeyTestPubAddr()
	s.cappedAgent("café", 400, recipient)
	otherOwner := s.cappedAgent("cafè", 400, recipient)

	_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("café", recipient, 400, 0))
	s.Require().NoError(err)

	// the other agent's update (cap disabled) must not clear café's window
	s.Require().NoError(s.updateCappedPolicy(otherOwner, "cafè", 0, recipient))
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("café", recipient, 1, 1))
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)
	s.Require().NoError(keeper.InvariantRecipientSpendWithinLimit(*s.k)(s.Ctx))
}

func (s *EscrowTestSuite) TestUpdateSpendPolicy_AgentIDWithNUL() {
	_, _, recipient := testdata.KeyTestPubAddr()
	id := "a\x00b"
	owner := s.registerAgent(id)

	_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx,
		types.NewMsgUpdateAgentSpendPolicy(owner.String(), id, spendDenom, math.NewInt(windowLimit), windowLen))
	s.Require().NoError(err, "uncapped policy")
	s.Require().NoError(s.updateCappedPolicy(owner, id, 400, recipient), "capped policy")
	_, err = s.msgServer.UpdateAgentSpendPolicy(s.Ctx,
		types.NewMsgUpdateAgentSpendPolicy(owner.String(), id, "", math.ZeroInt(), 0))
	s.Require().NoError(err, "disable spending")
}

// Vouchers in one batch accumulate against the same per-recipient window, and
// a voucher over the cap rolls back the whole batch.
func (s *EscrowTestSuite) TestSettleBatch_RecipientCapAccumulatesAcrossVouchers() {
	_, _, capped := testdata.KeyTestPubAddr()
	_, _, other := testdata.KeyTestPubAddr()
	s.cappedAgent("a1", 400, capped, other)

	_, err := s.settleBatchTx(s.batchMsg("a1",
		s.voucher("a1", capped, 300, 0),
		s.voucher("a1", other, 100, 1),
		s.voucher("a1", capped, 200, 2),
	))
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)
	s.Require().True(s.balance(capped).IsZero())
	s.Require().True(s.balance(other).IsZero())

	_, err = s.settleBatchTx(s.batchMsg("a1",
		s.voucher("a1", capped, 300, 0),
		s.voucher("a1", capped, 100, 1),
		s.voucher("a1", other, 400, 2),
	))
	s.Require().NoError(err)
	s.Require().Equal(math.NewInt(400), s.balance(capped))
	s.Require().Equal(math.NewInt(400), s.balance(other))
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", capped, 1, 3))
	s.Require().ErrorIs(err, types.ErrRecipientBudgetExceeded)
}

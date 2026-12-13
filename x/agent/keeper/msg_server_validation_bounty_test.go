package keeper_test

import (
	"bytes"
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/stretchr/testify/suite"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

const (
	bountyDenom    = "adym"
	bountyAmount   = 5_000
	bountyExpiry   = 50
	bountyReqStart = 10
)

// ValidationBountyTestSuite uses the real bank keeper and module account, with
// a fakeVerifier so attested verdicts can be produced locally.
type ValidationBountyTestSuite struct {
	apptesting.KeeperTestHelper

	k              *keeper.Keeper
	msgServer      types.MsgServer
	fee            sdk.Coin
	requester      sdk.AccAddress
	validatorOwner string
	hash           []byte
}

func TestValidationBountyTestSuite(t *testing.T) {
	suite.Run(t, new(ValidationBountyTestSuite))
}

func (s *ValidationBountyTestSuite) SetupTest() {
	s.App = apptesting.Setup(s.T())
	s.Ctx = s.App.NewContext(false).WithBlockHeight(bountyReqStart)
	key := s.App.GetKVStoreKeys()[types.StoreKey]
	s.k = keeper.NewKeeper(s.App.AppCodec(), runtime.NewKVStoreService(key), &fakeVerifier{}, s.App.BankKeeper, authtypes.NewModuleAddress(govtypes.ModuleName).String())
	s.msgServer = keeper.NewMsgServerImpl(*s.k)

	p, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	p.ValidationBountyExpiryBlocks = bountyExpiry
	s.Require().NoError(s.k.SetParams(s.Ctx, p))
	s.fee = p.ValidationRequestFee
	s.Require().True(s.fee.IsPositive())

	_, _, validatorOwner := testdata.KeyTestPubAddr()
	_, _, subjectOwner := testdata.KeyTestPubAddr()
	_, _, requester := testdata.KeyTestPubAddr()
	s.validatorOwner, s.requester = validatorOwner.String(), requester
	s.Require().NoError(s.k.SetAgent(s.Ctx, types.Agent{Id: "validator", Owner: s.validatorOwner, Active: true, Policy: policyA(), ActionSeq: 3}))
	s.Require().NoError(s.k.SetAgent(s.Ctx, types.Agent{Id: "subject", Owner: subjectOwner.String(), Active: true, Policy: policyB(), ActionSeq: 2}))
	s.hash = bytes.Repeat([]byte{1}, 32)
	s.FundAcc(requester, sdk.NewCoins(sdk.NewCoin(bountyDenom, s.fee.Amount.MulRaw(2).AddRaw(bountyAmount*2))))
}

func (s *ValidationBountyTestSuite) bounty() sdk.Coin {
	return sdk.NewInt64Coin(bountyDenom, bountyAmount)
}

func (s *ValidationBountyTestSuite) request(bounty sdk.Coin) error {
	msg := types.NewMsgRequestValidation(s.requester.String(), "validator", "subject", 1, s.hash, "")
	msg.Bounty = bounty
	_, err := s.msgServer.RequestValidation(s.Ctx, msg)
	return err
}

// respondAttested builds a verdict whose token equals the nonce the handler
// derives for the validator's current action sequence.
func (s *ValidationBountyTestSuite) respondAttested() error {
	validator, found := s.k.GetAgent(s.Ctx, "validator")
	s.Require().True(found)
	msg := &types.MsgRespondValidationAttested{Responder: s.validatorOwner, RequestHash: s.hash, Response: 100, Tag: "tee"}
	payload := types.AttestedValidationBytes(msg.RequestHash, msg.Response, msg.ResponseHash, msg.ResponseUri, msg.Tag, "subject", 1)
	msg.Token = types.ValidationNonce("validator", payload, validator.ActionSeq)
	_, err := s.msgServer.RespondValidationAttested(s.Ctx, msg)
	return err
}

func (s *ValidationBountyTestSuite) respondPlain() error {
	_, err := s.msgServer.RespondValidation(s.Ctx, types.NewMsgRespondValidation(s.validatorOwner, s.hash, 40, "", nil, "plain"))
	return err
}

func (s *ValidationBountyTestSuite) reclaim(requester string) error {
	_, err := s.msgServer.ReclaimValidationBounty(s.Ctx, types.NewMsgReclaimValidationBounty(requester, s.hash))
	return err
}

func (s *ValidationBountyTestSuite) requesterBalance() math.Int {
	return s.App.BankKeeper.GetBalance(s.Ctx, s.requester, bountyDenom).Amount
}

func (s *ValidationBountyTestSuite) moduleBalance() math.Int {
	return s.App.BankKeeper.GetBalance(s.Ctx, authtypes.NewModuleAddress(types.ModuleName), bountyDenom).Amount
}

func (s *ValidationBountyTestSuite) validatorEscrow() math.Int {
	return s.k.GetEscrowBalance(s.Ctx, "validator").AmountOf(bountyDenom)
}

func (s *ValidationBountyTestSuite) requireInt(expected, actual math.Int) {
	s.T().Helper()
	s.Require().True(expected.Equal(actual), "expected %s, got %s", expected, actual)
}

func (s *ValidationBountyTestSuite) storedRequest() types.ValidationRequest {
	req, found := s.k.GetValidationRequest(s.Ctx, s.hash)
	s.Require().True(found)
	return req
}

func (s *ValidationBountyTestSuite) countEvents(eventType string) int {
	n := 0
	for _, e := range s.Ctx.EventManager().Events() {
		if e.Type == eventType {
			n++
		}
	}
	return n
}

func (s *ValidationBountyTestSuite) TestRequestEscrowsBountyAndBurnsFee() {
	balance, module := s.requesterBalance(), s.moduleBalance()
	supply := s.App.BankKeeper.GetSupply(s.Ctx, bountyDenom).Amount

	s.Require().NoError(s.request(s.bounty()))

	s.requireInt(balance.Sub(s.fee.Amount).SubRaw(bountyAmount), s.requesterBalance())
	s.requireInt(module.AddRaw(bountyAmount), s.moduleBalance())
	s.requireInt(supply.Sub(s.fee.Amount), s.App.BankKeeper.GetSupply(s.Ctx, bountyDenom).Amount)
	req := s.storedRequest()
	s.Require().Equal(s.bounty(), req.Bounty)
	s.Require().False(req.BountyClaimed)
	s.Require().Zero(s.validatorEscrow().Int64())
	s.Require().Equal(1, s.countEvents("dymensionxyz.dymension.agent.EventRequestValidation"))
}

func (s *ValidationBountyTestSuite) TestRequestRejectsUnaffordableBounty() {
	err := s.request(sdk.NewCoin(bountyDenom, s.requesterBalance()))
	s.Require().Error(err)
	_, found := s.k.GetValidationRequest(s.Ctx, s.hash)
	s.Require().False(found)
}

func (s *ValidationBountyTestSuite) TestFirstAttestedVerdictClaimsBountyOnce() {
	s.Require().NoError(s.request(s.bounty()))
	module := s.moduleBalance()

	s.Require().NoError(s.respondAttested())
	s.Require().Equal(int64(bountyAmount), s.validatorEscrow().Int64())
	s.Require().True(s.storedRequest().BountyClaimed)
	s.Require().Equal(1, s.countEvents("dymensionxyz.dymension.agent.EventClaimValidationBounty"))
	s.requireInt(module, s.moduleBalance())

	s.Require().NoError(s.respondAttested())
	s.Require().Equal(int64(bountyAmount), s.validatorEscrow().Int64())
	s.Require().Equal(1, s.countEvents("dymensionxyz.dymension.agent.EventClaimValidationBounty"))
	s.Require().Equal(uint64(2), s.storedRequest().ResponseCount)

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
	s.Require().ErrorIs(s.reclaim(s.requester.String()), gerrc.ErrInvalidArgument)

	_, err := s.msgServer.WithdrawAgentEscrow(s.Ctx, types.NewMsgWithdrawAgentEscrow(s.validatorOwner, "validator", sdk.NewCoins(s.bounty())))
	s.Require().NoError(err)
	s.requireInt(module.SubRaw(bountyAmount), s.moduleBalance())

	s.Require().NoError(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx))
}

func (s *ValidationBountyTestSuite) TestPlainVerdictDoesNotClaimBounty() {
	s.Require().NoError(s.request(s.bounty()))

	s.Require().NoError(s.respondPlain())
	s.Require().Zero(s.validatorEscrow().Int64())
	s.Require().False(s.storedRequest().BountyClaimed)
	s.Require().Zero(s.countEvents("dymensionxyz.dymension.agent.EventClaimValidationBounty"))

	s.Require().NoError(s.respondAttested())
	s.Require().Equal(int64(bountyAmount), s.validatorEscrow().Int64())
}

// At the reclaim height the bounty belongs to the requester regardless of tx
// order: an attested verdict landing first records the verdict but does not
// claim, so the requester's reclaim in the same block still succeeds.
func (s *ValidationBountyTestSuite) TestAttestedVerdictAtExpiryHeightDoesNotClaim() {
	s.Require().NoError(s.request(s.bounty()))
	balance, module := s.requesterBalance(), s.moduleBalance()

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
	s.Require().NoError(s.respondAttested())
	s.Require().Zero(s.validatorEscrow().Int64())
	req := s.storedRequest()
	s.Require().False(req.BountyClaimed)
	s.Require().Equal(uint64(1), req.ResponseCount)
	s.Require().Zero(s.countEvents("dymensionxyz.dymension.agent.EventClaimValidationBounty"))

	s.Require().NoError(s.reclaim(s.requester.String()))
	s.requireInt(balance.AddRaw(bountyAmount), s.requesterBalance())
	s.requireInt(module.SubRaw(bountyAmount), s.moduleBalance())
	s.Require().True(s.storedRequest().BountyClaimed)
	s.Require().NoError(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx))
}

func (s *ValidationBountyTestSuite) TestAttestedVerdictBeforeExpiryHeightClaims() {
	s.Require().NoError(s.request(s.bounty()))

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry - 1)
	s.Require().NoError(s.respondAttested())
	s.Require().Equal(int64(bountyAmount), s.validatorEscrow().Int64())
	s.Require().True(s.storedRequest().BountyClaimed)

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
	s.Require().ErrorContains(s.reclaim(s.requester.String()), "no reclaimable bounty")
}

func (s *ValidationBountyTestSuite) TestReclaimAfterExpiry() {
	s.Require().NoError(s.request(s.bounty()))
	balance, module := s.requesterBalance(), s.moduleBalance()

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry - 1)
	err := s.reclaim(s.requester.String())
	s.Require().ErrorIs(err, gerrc.ErrInvalidArgument)
	s.Require().ErrorContains(err, "bounty not yet expired")

	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
	_, _, stranger := testdata.KeyTestPubAddr()
	s.Require().ErrorIs(s.reclaim(stranger.String()), types.ErrUnauthorized)
	s.requireInt(balance, s.requesterBalance())

	s.Require().NoError(s.reclaim(s.requester.String()))
	s.requireInt(balance.AddRaw(bountyAmount), s.requesterBalance())
	s.requireInt(module.SubRaw(bountyAmount), s.moduleBalance())
	req := s.storedRequest()
	s.Require().True(req.BountyClaimed)
	s.Require().True(req.Bounty.IsZero())
	s.Require().Equal(1, s.countEvents("dymensionxyz.dymension.agent.EventReclaimValidationBounty"))

	err = s.reclaim(s.requester.String())
	s.Require().ErrorContains(err, "no reclaimable bounty")
	s.requireInt(balance.AddRaw(bountyAmount), s.requesterBalance())

	s.Require().NoError(s.respondAttested())
	s.Require().Zero(s.validatorEscrow().Int64())
}

func (s *ValidationBountyTestSuite) TestNoBountyKeepsCurrentBehavior() {
	for name, bounty := range map[string]sdk.Coin{"unset": {}, "zero": sdk.NewInt64Coin(bountyDenom, 0)} {
		s.Run(name, func() {
			s.SetupTest()
			balance, module := s.requesterBalance(), s.moduleBalance()

			s.Require().NoError(s.request(bounty))
			s.requireInt(balance.Sub(s.fee.Amount), s.requesterBalance())
			s.requireInt(module, s.moduleBalance())
			s.Require().False(s.storedRequest().BountyClaimed)

			s.Require().NoError(s.respondAttested())
			s.Require().Zero(s.validatorEscrow().Int64())
			s.Require().Zero(s.countEvents("dymensionxyz.dymension.agent.EventClaimValidationBounty"))

			s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
			s.Require().ErrorContains(s.reclaim(s.requester.String()), "no reclaimable bounty")
		})
	}
}

func (s *ValidationBountyTestSuite) TestReclaimMissingRequest() {
	s.Require().ErrorIs(s.reclaim(s.requester.String()), types.ErrValidationRequestNotFound)
}

func (s *ValidationBountyTestSuite) TestGenesisRoundTripsBounty() {
	s.Require().NoError(s.request(s.bounty()))
	claimedHash := s.hash
	s.Require().NoError(s.respondAttested())
	s.hash = bytes.Repeat([]byte{2}, 32)
	s.Require().NoError(s.request(s.bounty()))

	exported := keeper.ExportGenesis(s.Ctx, s.k)
	s.Require().NoError(exported.Validate())
	cdc := codec.NewProtoCodec(s.App.InterfaceRegistry())
	bz, err := cdc.MarshalJSON(exported)
	s.Require().NoError(err)
	var imported types.GenesisState
	s.Require().NoError(cdc.UnmarshalJSON(bz, &imported))

	ctx, k, _ := setup(s.T())
	keeper.InitGenesis(ctx, k, imported)
	claimed, found := k.GetValidationRequest(ctx, claimedHash)
	s.Require().True(found)
	s.Require().Equal(s.bounty(), claimed.Bounty)
	s.Require().True(claimed.BountyClaimed)
	open, found := k.GetValidationRequest(ctx, s.hash)
	s.Require().True(found)
	s.Require().Equal(s.bounty(), open.Bounty)
	s.Require().False(open.BountyClaimed)
	p, err := k.GetParams(ctx)
	s.Require().NoError(err)
	s.Require().Equal(uint64(bountyExpiry), p.ValidationBountyExpiryBlocks)
}

func (s *ValidationBountyTestSuite) TestMigrate4to5_DefaultsBountyExpiry() {
	p, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	p.ValidationBountyExpiryBlocks = 0
	s.Require().NoError(s.k.SetParams(s.Ctx, p))

	s.Require().NoError(keeper.NewMigrator(*s.k).Migrate4to5(s.Ctx))

	p, err = s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(uint64(types.DefaultValidationBountyExpiryBlocks), p.ValidationBountyExpiryBlocks)
}

// restartFromZeroHeightExport runs the zero-height export preparation at
// exportHeight, round-trips the agent genesis through JSON, and imports it
// into a fresh app whose module account holds the escrowed coins, as the bank
// genesis would carry them. The suite then points at the restarted chain.
func (s *ValidationBountyTestSuite) restartFromZeroHeightExport(exportHeight int64) {
	ctx := s.Ctx.WithBlockHeight(exportHeight)
	s.Require().NoError(s.k.RebaseLastActionHeights(ctx, exportHeight))
	s.Require().NoError(s.k.RebaseBountyHeights(ctx, exportHeight))
	exported := keeper.ExportGenesis(ctx, s.k)
	s.Require().NoError(exported.Validate())
	cdc := codec.NewProtoCodec(s.App.InterfaceRegistry())
	bz, err := cdc.MarshalJSON(exported)
	s.Require().NoError(err)
	var imported types.GenesisState
	s.Require().NoError(cdc.UnmarshalJSON(bz, &imported))
	escrowed := s.App.BankKeeper.GetAllBalances(ctx, authtypes.NewModuleAddress(types.ModuleName))

	s.App = apptesting.Setup(s.T())
	s.Ctx = s.App.NewContext(false).WithBlockHeight(1)
	key := s.App.GetKVStoreKeys()[types.StoreKey]
	s.k = keeper.NewKeeper(s.App.AppCodec(), runtime.NewKVStoreService(key), &fakeVerifier{}, s.App.BankKeeper, authtypes.NewModuleAddress(govtypes.ModuleName).String())
	s.msgServer = keeper.NewMsgServerImpl(*s.k)
	keeper.InitGenesis(s.Ctx, s.k, imported)
	if !escrowed.IsZero() {
		s.FundModuleAcc(types.ModuleName, escrowed)
	}
	s.Require().NoError(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx))
}

// A request opened at 990 with a 100-block expiry has 90 blocks left at export
// height 1000. After the restart the validator can still claim at height 89
// and only the requester can collect from height 90; an already-expired bounty
// stays expired. Throughout, the recorded inclusion heights of the request,
// its response, and a bounty-free request are unchanged history.
func (s *ValidationBountyTestSuite) TestZeroHeightExportPreservesBountyWindow() {
	const exportHeight, expiry = 1000, 100
	plainHash := bytes.Repeat([]byte{3}, 32)
	open := func(requestHeight int64) {
		s.SetupTest()
		p, err := s.k.GetParams(s.Ctx)
		s.Require().NoError(err)
		p.ValidationBountyExpiryBlocks = expiry
		s.Require().NoError(s.k.SetParams(s.Ctx, p))
		s.Ctx = s.Ctx.WithBlockHeight(requestHeight)
		s.Require().NoError(s.request(s.bounty()))
		bountyHash := s.hash
		s.hash = plainHash
		s.Require().NoError(s.request(sdk.Coin{}))
		s.hash = bountyHash
		s.Ctx = s.Ctx.WithBlockHeight(requestHeight + 5)
		s.Require().NoError(s.respondPlain())

		s.restartFromZeroHeightExport(exportHeight)

		req := s.storedRequest()
		s.Require().Equal(requestHeight, req.Height)
		s.Require().Equal(requestHeight-exportHeight, req.BountyHeight)
		resp, found := s.k.GetValidationResponse(s.Ctx, s.hash, 0)
		s.Require().True(found)
		s.Require().Equal(requestHeight+5, resp.Height)
		plain, found := s.k.GetValidationRequest(s.Ctx, plainHash)
		s.Require().True(found)
		s.Require().Equal(requestHeight, plain.Height)
		s.Require().Zero(plain.BountyHeight)
	}

	s.Run("last claimable block", func() {
		open(990)
		s.Ctx = s.Ctx.WithBlockHeight(89)
		s.Require().ErrorContains(s.reclaim(s.requester.String()), "bounty not yet expired")
		s.Require().NoError(s.respondAttested())
		s.Require().Equal(int64(bountyAmount), s.validatorEscrow().Int64())
		s.Require().True(s.storedRequest().BountyClaimed)
	})
	s.Run("first reclaimable block", func() {
		open(990)
		s.Ctx = s.Ctx.WithBlockHeight(90)
		s.Require().NoError(s.respondAttested())
		s.Require().Zero(s.validatorEscrow().Int64())
		s.Require().False(s.storedRequest().BountyClaimed)
		s.Require().NoError(s.reclaim(s.requester.String()))
		s.requireInt(math.NewInt(bountyAmount), s.requesterBalance())
	})
	s.Run("already expired stays expired", func() {
		open(890)
		s.Require().NoError(s.respondAttested())
		s.Require().Zero(s.validatorEscrow().Int64())
		s.Require().NoError(s.reclaim(s.requester.String()))
		s.requireInt(math.NewInt(bountyAmount), s.requesterBalance())
	})
}

// Agent ledgers alone are fully backed here, but an open bounty is a further
// obligation: reclaiming it would leave the ledgers underfunded.
func (s *ValidationBountyTestSuite) TestEscrowSolvencyCountsOpenBounties() {
	g := keeper.ExportGenesis(s.Ctx, s.k)
	g.Escrows = []types.AgentEscrow{{AgentId: "validator", Balance: sdk.NewCoins(sdk.NewInt64Coin(bountyDenom, 100))}}
	g.ValidationRequests = []types.ValidationRequest{{RequestHash: s.hash, Requester: s.requester.String(), ValidatorId: "validator", AgentId: "subject", Height: bountyReqStart, Bounty: sdk.NewInt64Coin(bountyDenom, 50)}}
	s.Require().NoError(g.Validate())
	keeper.InitGenesis(s.Ctx, s.k, *g)
	s.FundModuleAcc(types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(bountyDenom, 100)))
	s.Require().ErrorContains(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx), "escrow obligations exceed module account balance")

	s.FundModuleAcc(types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(bountyDenom, 50)))
	s.Require().NoError(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx))
}

// requireExactlyBacked asserts the invariant passes now and breaks as soon as
// one coin leaves the module account, so each obligation is counted exactly
// once: an omitted one would survive the removal, a doubled one fail now.
func (s *ValidationBountyTestSuite) requireExactlyBacked() {
	s.T().Helper()
	s.Require().NoError(keeper.InvariantEscrowSolvency(*s.k)(s.Ctx))
	short, _ := s.Ctx.CacheContext()
	_, _, sink := testdata.KeyTestPubAddr()
	s.Require().NoError(s.App.BankKeeper.SendCoinsFromModuleToAccount(short, types.ModuleName, sink, sdk.NewCoins(sdk.NewInt64Coin(bountyDenom, 1))))
	s.Require().Error(keeper.InvariantEscrowSolvency(*s.k)(short))
}

// Exactly backed open, claimed, expired-unreclaimed and refunded bounties all
// pass, each counted once.
func (s *ValidationBountyTestSuite) TestEscrowSolvencyBackedBountyStates() {
	s.Require().NoError(s.request(s.bounty()))
	s.requireInt(math.NewInt(bountyAmount), s.moduleBalance())
	s.requireExactlyBacked() // open

	s.Require().NoError(s.respondAttested())
	s.requireExactlyBacked() // claimed into the validator ledger

	s.hash = bytes.Repeat([]byte{2}, 32)
	s.Require().NoError(s.request(s.bounty()))
	s.Ctx = s.Ctx.WithBlockHeight(bountyReqStart + bountyExpiry)
	s.requireExactlyBacked() // claimed plus expired awaiting reclaim

	s.Require().NoError(s.reclaim(s.requester.String()))
	s.requireInt(math.NewInt(bountyAmount), s.moduleBalance())
	s.requireExactlyBacked() // refunded
}

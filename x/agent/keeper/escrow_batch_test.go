package keeper_test

import (
	"bytes"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	abci "github.com/cometbft/cometbft/abci/types"
	sdkclient "github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"

	"github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

// voucher builds a voucher whose token equals the nonce the handler derives at
// seq, so the fake verifier accepts it only at that seq.
func (s *EscrowTestSuite) voucher(id string, recipient sdk.AccAddress, amt int64, seq uint64) types.AttestedTransferVoucher {
	v := types.AttestedTransferVoucher{
		Recipient:      recipient.String(),
		Amount:         math.NewInt(amt),
		DeadlineHeight: uint64(s.Ctx.BlockHeight()) + deadlineSlack, //nolint:gosec // test height is never negative
		Memo:           []byte("v"),
	}
	signVoucher(s.Ctx.ChainID(), id, &v, seq)
	return v
}

// signVoucher re-mints v's token over its current fields, as the enclave
// would.
func signVoucher(chainID, id string, v *types.AttestedTransferVoucher, seq uint64) {
	payload := types.AttestedTransferBytes(v.Recipient, spendDenom, v.Amount, v.DeadlineHeight, v.Memo)
	v.Token = types.TransferNonce(chainID, id, payload, seq)
}

func (s *EscrowTestSuite) batchMsg(id string, vouchers ...types.AttestedTransferVoucher) *types.MsgSettleAttestedTransferBatch {
	_, _, sub := testdata.KeyTestPubAddr()
	return &types.MsgSettleAttestedTransferBatch{Submitter: sub.String(), AgentId: id, Vouchers: vouchers}
}

// settleBatchTx runs the handler the way the SDK runs a tx message: in a
// cached context that is only written back on success, so a failing voucher
// reverts every earlier voucher of the batch.
func (s *EscrowTestSuite) settleBatchTx(msg *types.MsgSettleAttestedTransferBatch) (*types.MsgSettleAttestedTransferBatchResponse, error) {
	cacheCtx, write := s.Ctx.CacheContext()
	res, err := s.msgServer.SettleAttestedTransferBatch(cacheCtx, msg)
	if err == nil {
		write()
	}
	return res, err
}

type batchSnapshot struct {
	escrow, module math.Int
	recipients     []math.Int
	agent          types.Agent
	logEntries     int
}

func (s *EscrowTestSuite) snapshot(id string, recipients ...sdk.AccAddress) batchSnapshot {
	agent, found := s.k.GetAgent(s.Ctx, id)
	s.Require().True(found)
	snap := batchSnapshot{
		escrow: s.k.GetEscrowBalance(s.Ctx, id).AmountOf(spendDenom),
		module: s.moduleBalance(),
		agent:  agent,
	}
	for _, r := range recipients {
		snap.recipients = append(snap.recipients, s.App.BankKeeper.GetBalance(s.Ctx, r, spendDenom).Amount)
	}
	for seq := uint64(0); ; seq++ {
		if _, found := s.k.GetActionLogEntry(s.Ctx, id, seq); !found {
			break
		}
		snap.logEntries++
	}
	return snap
}

func (s *EscrowTestSuite) eventsOfType(typ string) []sdk.Event {
	var out []sdk.Event
	for _, e := range s.Ctx.EventManager().Events() {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (s *EscrowTestSuite) TestSettleBatch_HappyPath() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 1000)
	_, _, r1 := testdata.KeyTestPubAddr()
	_, _, r2 := testdata.KeyTestPubAddr()

	// an earlier action moves the start seq off zero
	_, err := s.msgServer.SubmitAttestedAction(s.Ctx, validMsg(s.T(), s.Ctx, "a1", []byte("p0"), 0))
	s.Require().NoError(err)

	s.Ctx = s.Ctx.WithEventManager(sdk.NewEventManager())
	msg := s.batchMsg("a1",
		s.voucher("a1", r1, 100, 1),
		s.voucher("a1", r2, 200, 2),
		s.voucher("a1", r1, 300, 3),
	)
	res, err := s.settleBatchTx(msg)
	s.Require().NoError(err)
	s.Require().Equal(uint64(1), res.StartSeq)
	s.Require().Equal(uint64(3), res.Count)

	s.Require().Equal(math.NewInt(400), s.App.BankKeeper.GetBalance(s.Ctx, r1, spendDenom).Amount)
	s.Require().Equal(math.NewInt(200), s.App.BankKeeper.GetBalance(s.Ctx, r2, spendDenom).Amount)
	s.Require().Equal(math.NewInt(400), s.k.GetEscrowBalance(s.Ctx, "a1").AmountOf(spendDenom))
	s.Require().Equal(math.NewInt(400), s.moduleBalance())

	agent, _ := s.k.GetAgent(s.Ctx, "a1")
	s.Require().Equal(uint64(4), agent.ActionSeq)
	s.Require().Equal(math.NewInt(600), agent.SpendWindowSpent)
	s.Require().Equal(s.Ctx.BlockHeight(), agent.LastActionHeight)
	for i, v := range msg.Vouchers {
		entry, found := s.k.GetActionLogEntry(s.Ctx, "a1", uint64(1+i))
		s.Require().True(found, "seq %d", 1+i)
		s.Require().Equal(types.AttestedTransferBytes(v.Recipient, spendDenom, v.Amount, v.DeadlineHeight, v.Memo), entry.Payload)
	}

	transfers := s.eventsOfType("dymensionxyz.dymension.agent.EventAttestedTransfer")
	s.Require().Len(transfers, 3)
	for i, e := range transfers {
		seq, ok := e.GetAttribute("seq")
		s.Require().True(ok)
		s.Require().Equal([]string{"1", "2", "3"}[i], seq.Value)
	}
	batches := s.eventsOfType("dymensionxyz.dymension.agent.EventAttestedTransferBatch")
	s.Require().Len(batches, 1)
	for key, want := range map[string]string{
		"agent_id":  "a1",
		"start_seq": "1",
		"count":     "3",
		"submitter": msg.Submitter,
	} {
		attr, ok := batches[0].GetAttribute(key)
		s.Require().True(ok, key)
		s.Require().Equal(want, attr.Value, key)
	}

	inv := keeper.AllInvariants(*s.k)
	invMsg, broken := inv(s.Ctx)
	s.Require().False(broken, invMsg)
}

// TestSettleBatch_AllOrNothing fails the last voucher of a batch whose
// earlier vouchers are valid, and checks nothing at all was settled.
func (s *EscrowTestSuite) TestSettleBatch_AllOrNothing() {
	_, _, r1 := testdata.KeyTestPubAddr()
	_, _, r2 := testdata.KeyTestPubAddr()

	tests := []struct {
		name    string
		setup   func()
		last    func() types.AttestedTransferVoucher
		wantErr error
		wantMsg string
	}{
		{
			name:    "forged token",
			last:    func() types.AttestedTransferVoucher { v := s.voucher("a1", r2, 10, 2); v.Token = "forged"; return v },
			wantMsg: "voucher 2: verify attestation",
		},
		{
			name: "token for a different amount",
			last: func() types.AttestedTransferVoucher {
				v := s.voucher("a1", r2, 10, 2)
				v.Amount = math.NewInt(11)
				return v
			},
			wantMsg: "verify attestation",
		},
		{
			name: "token for another chain",
			last: func() types.AttestedTransferVoucher {
				v := s.voucher("a1", r2, 10, 2)
				signVoucher(s.Ctx.ChainID()+"-fork", "a1", &v, 2)
				return v
			},
			wantMsg: "voucher 2: verify attestation",
		},
		{
			name:    "over window budget",
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, windowLimit-200+1, 2) },
			wantErr: types.ErrSpendBudgetExceeded,
		},
		{
			name: "insufficient escrow",
			setup: func() {
				owner := s.agentOwner("a1")
				_, err := s.msgServer.WithdrawAgentEscrow(s.Ctx, types.NewMsgWithdrawAgentEscrow(owner, "a1",
					sdk.NewCoins(sdk.NewCoin(spendDenom, math.NewInt(5000-250)))))
				s.Require().NoError(err)
			},
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, 51, 2) },
			wantErr: types.ErrInsufficientEscrow,
		},
		{
			name: "disallowed recipient",
			setup: func() {
				agent, _ := s.k.GetAgent(s.Ctx, "a1")
				agent.SpendRecipientAllowlist = []string{r1.String()}
				s.Require().NoError(s.k.SetAgent(s.Ctx, agent))
			},
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, 10, 2) },
			wantErr: types.ErrRecipientNotAllowed,
		},
		{
			name:  "deadline passed",
			setup: func() { s.Ctx = s.Ctx.WithBlockHeight(10) },
			last: func() types.AttestedTransferVoucher {
				v := s.voucher("a1", r2, 10, 2)
				v.DeadlineHeight = uint64(s.Ctx.BlockHeight()) - 1 //nolint:gosec // test height is never negative
				signVoucher(s.Ctx.ChainID(), "a1", &v, 2)
				return v
			},
			wantErr: types.ErrTransferDeadlinePassed,
		},
		{
			name: "deadline beyond horizon",
			last: func() types.AttestedTransferVoucher {
				params, err := s.k.GetParams(s.Ctx)
				s.Require().NoError(err)
				v := s.voucher("a1", r2, 10, 2)
				v.DeadlineHeight = uint64(s.Ctx.BlockHeight()) + params.MaxTransferDeadlineHorizonBlocks + 1 //nolint:gosec // test height is never negative
				signVoucher(s.Ctx.ChainID(), "a1", &v, 2)
				return v
			},
			wantErr: types.ErrTransferDeadlineTooFar,
		},
		{
			name: "payload over max action bytes",
			last: func() types.AttestedTransferVoucher {
				params, err := s.k.GetParams(s.Ctx)
				s.Require().NoError(err)
				v := s.voucher("a1", r2, 10, 2)
				v.Memo = make([]byte, params.MaxActionBytes)
				signVoucher(s.Ctx.ChainID(), "a1", &v, 2)
				return v
			},
			wantMsg: "max action bytes",
		},
		{
			name: "spending disabled",
			setup: func() {
				_, err := s.msgServer.UpdateAgentSpendPolicy(s.Ctx,
					types.NewMsgUpdateAgentSpendPolicy(s.agentOwner("a1"), "a1", "", math.ZeroInt(), 0))
				s.Require().NoError(err)
			},
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, 10, 2) },
			wantErr: types.ErrSpendingDisabled,
		},
		{
			name: "revoked policy",
			setup: func() {
				agent, _ := s.k.GetAgent(s.Ctx, "a1")
				fp, err := types.PolicyFingerprint(agent.Policy)
				s.Require().NoError(err)
				s.Require().NoError(s.k.SetRevoked(s.Ctx, fp))
			},
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, 10, 2) },
			wantMsg: "policy revoked",
		},
		{
			name: "deactivated agent",
			setup: func() {
				_, err := s.msgServer.DeactivateAgent(s.Ctx, &types.MsgDeactivateAgent{Owner: s.agentOwner("a1"), AgentId: "a1"})
				s.Require().NoError(err)
			},
			last:    func() types.AttestedTransferVoucher { return s.voucher("a1", r2, 10, 2) },
			wantMsg: "not active",
		},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.spendingAgent("a1")
			s.fundEscrow("a1", 5000)
			if tc.setup != nil {
				tc.setup()
			}
			before := s.snapshot("a1", r1, r2)
			eventsBefore := len(s.Ctx.EventManager().Events())

			_, err := s.settleBatchTx(s.batchMsg("a1",
				s.voucher("a1", r1, 100, 0),
				s.voucher("a1", r1, 100, 1),
				tc.last(),
			))
			if tc.wantErr != nil {
				s.Require().ErrorIs(err, tc.wantErr)
			}
			if tc.wantMsg != "" {
				s.Require().ErrorContains(err, tc.wantMsg)
			}
			s.Require().Error(err)

			s.Require().Equal(before, s.snapshot("a1", r1, r2))
			s.Require().Equal(eventsBefore, len(s.Ctx.EventManager().Events()))
		})
	}
}

func (s *EscrowTestSuite) agentOwner(id string) string {
	agent, found := s.k.GetAgent(s.Ctx, id)
	s.Require().True(found)
	return agent.Owner
}

func (s *EscrowTestSuite) TestSettleBatch_GapOrReorderRejected() {
	_, _, r := testdata.KeyTestPubAddr()
	tests := []struct {
		name string
		seqs []uint64
	}{
		{"gap", []uint64{0, 2}},
		{"reordered", []uint64{1, 0}},
		{"starts after current seq", []uint64{1, 2}},
		{"duplicate seq", []uint64{0, 0}},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.spendingAgent("a1")
			s.fundEscrow("a1", 1000)
			var vouchers []types.AttestedTransferVoucher
			for _, seq := range tc.seqs {
				vouchers = append(vouchers, s.voucher("a1", r, 10, seq))
			}
			before := s.snapshot("a1", r)
			_, err := s.settleBatchTx(s.batchMsg("a1", vouchers...))
			s.Require().ErrorContains(err, "verify attestation")
			s.Require().Equal(before, s.snapshot("a1", r))
		})
	}

	// a voucher run issued at seq 0 is unsettleable once another attested
	// action consumes seq 0 first
	s.SetupTest()
	s.spendingAgent("a1")
	s.fundEscrow("a1", 1000)
	held := s.batchMsg("a1", s.voucher("a1", r, 10, 0), s.voucher("a1", r, 10, 1))
	_, err := s.msgServer.SubmitAttestedAction(s.Ctx, validMsg(s.T(), s.Ctx, "a1", []byte("p0"), 0))
	s.Require().NoError(err)
	_, err = s.settleBatchTx(held)
	s.Require().ErrorContains(err, "voucher 0: verify attestation")
}

func (s *EscrowTestSuite) TestSettleBatch_SizeCap() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 1000)
	_, _, r := testdata.KeyTestPubAddr()
	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.MaxSettleBatchSize = 2
	s.Require().NoError(s.k.SetParams(s.Ctx, params))

	before := s.snapshot("a1", r)
	_, err = s.settleBatchTx(s.batchMsg("a1",
		s.voucher("a1", r, 10, 0), s.voucher("a1", r, 10, 1), s.voucher("a1", r, 10, 2)))
	s.Require().ErrorContains(err, "max settle batch size")
	s.Require().Equal(before, s.snapshot("a1", r))
	s.Require().Zero(s.verifier.calls)

	res, err := s.settleBatchTx(s.batchMsg("a1", s.voucher("a1", r, 10, 0), s.voucher("a1", r, 10, 1)))
	s.Require().NoError(err)
	s.Require().Equal(uint64(2), res.Count)

	_, err = s.settleBatchTx(s.batchMsg("a1"))
	s.Require().ErrorContains(err, "vouchers")
}

// TestSettleBatch_AggregateVelocity checks the window cap applies to the sum
// of a batch, including what was already spent earlier in the window.
func (s *EscrowTestSuite) TestSettleBatch_AggregateVelocity() {
	_, _, r := testdata.KeyTestPubAddr()
	const priorSpend = 400
	remaining := int64(windowLimit - priorSpend)

	tests := []struct {
		name    string
		amounts []int64
		wantErr bool
	}{
		{name: "exactly fills remaining budget", amounts: []int64{remaining - 1, 1}},
		{name: "one over remaining budget", amounts: []int64{remaining, 1}, wantErr: true},
		{name: "sum over budget though each voucher fits", amounts: []int64{remaining / 2, remaining / 2, remaining / 2}, wantErr: true},
	}
	for _, tc := range tests {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.spendingAgent("a1")
			s.fundEscrow("a1", 5000)
			s.Ctx = s.Ctx.WithBlockHeight(15)
			_, err := s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", r, priorSpend, 0))
			s.Require().NoError(err)

			var vouchers []types.AttestedTransferVoucher
			for i, amt := range tc.amounts {
				vouchers = append(vouchers, s.voucher("a1", r, amt, uint64(1+i)))
			}
			before := s.snapshot("a1", r)
			_, err = s.settleBatchTx(s.batchMsg("a1", vouchers...))
			if tc.wantErr {
				s.Require().ErrorIs(err, types.ErrSpendBudgetExceeded)
				s.Require().Equal(before, s.snapshot("a1", r))
				return
			}
			s.Require().NoError(err)
			agent, _ := s.k.GetAgent(s.Ctx, "a1")
			s.Require().Equal(math.NewInt(windowLimit), agent.SpendWindowSpent)
			s.Require().True(agent.RemainingWindowBudget(19).IsZero())
		})
	}
}

func (s *EscrowTestSuite) TestSettleBatch_ReplayRejected() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 1000)
	_, _, r := testdata.KeyTestPubAddr()

	msg := s.batchMsg("a1", s.voucher("a1", r, 10, 0), s.voucher("a1", r, 20, 1))
	_, err := s.settleBatchTx(msg)
	s.Require().NoError(err)

	before := s.snapshot("a1", r)
	_, err = s.settleBatchTx(msg)
	s.Require().ErrorContains(err, "verify attestation")
	s.Require().Equal(before, s.snapshot("a1", r))
	s.Require().Equal(math.NewInt(30), s.App.BankKeeper.GetBalance(s.Ctx, r, spendDenom).Amount)

	// the next single transfer continues from the batch's end seq
	_, err = s.msgServer.SubmitAttestedTransfer(s.Ctx, s.transferMsg("a1", r, 5, 2))
	s.Require().NoError(err)
}

func (s *EscrowTestSuite) TestSettleBatch_UnknownAgentRejected() {
	_, _, r := testdata.KeyTestPubAddr()
	_, err := s.settleBatchTx(s.batchMsg("ghost", s.voucher("ghost", r, 1, 0)))
	s.Require().ErrorContains(err, "not found")
}

func (s *EscrowTestSuite) TestMigrate5to6_DefaultsMaxSettleBatchSize() {
	params := types.DefaultParams()
	params.MaxSettleBatchSize = 0
	s.Require().NoError(s.k.SetParams(s.Ctx, params))

	s.Require().NoError(keeper.NewMigrator(*s.k).Migrate5to6(s.Ctx))

	params, err := s.k.GetParams(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(uint64(types.DefaultMaxSettleBatchSize), params.MaxSettleBatchSize)
	s.Require().NoError(params.Validate())
}

type cacheMultiStore = storetypes.CacheMultiStore

// countingMultiStore counts Set calls on one key of one store as the keeper
// issues them, before any cache layer can coalesce repeated writes.
type countingMultiStore struct {
	// embedded under an alias so the field does not shadow the
	// CacheMultiStore() method
	cacheMultiStore
	storeKey storetypes.StoreKey
	key      []byte
	sets     *int
}

func (m countingMultiStore) GetKVStore(k storetypes.StoreKey) storetypes.KVStore {
	st := m.cacheMultiStore.GetKVStore(k)
	if k != m.storeKey {
		return st
	}
	return countingKVStore{KVStore: st, key: m.key, sets: m.sets}
}

type countingKVStore struct {
	storetypes.KVStore
	key  []byte
	sets *int
}

func (s countingKVStore) Set(key, value []byte) {
	if bytes.Equal(key, s.key) {
		*s.sets++
	}
	s.KVStore.Set(key, value)
}

// agentWrites runs fn on a child of the test context and counts writes to
// id's agent record.
func (s *EscrowTestSuite) agentWrites(id string, fn func(ctx sdk.Context)) int {
	writes := 0
	ms := countingMultiStore{
		cacheMultiStore: s.Ctx.MultiStore().CacheMultiStore(),
		storeKey:        s.App.GetKVStoreKeys()[types.StoreKey],
		key:             append(append([]byte{}, types.KeyAgents...), id...),
		sets:            &writes,
	}
	fn(s.Ctx.WithMultiStore(ms))
	return writes
}

func (s *EscrowTestSuite) TestSettleBatch_PersistsAgentOncePerMessage() {
	s.spendingAgent("a1")
	s.fundEscrow("a1", 1000)
	_, _, r := testdata.KeyTestPubAddr()

	batch := s.batchMsg("a1", s.voucher("a1", r, 10, 0), s.voucher("a1", r, 20, 1), s.voucher("a1", r, 30, 2))
	s.Require().Equal(1, s.agentWrites("a1", func(ctx sdk.Context) {
		res, err := s.msgServer.SettleAttestedTransferBatch(ctx, batch)
		s.Require().NoError(err)
		s.Require().Equal(uint64(3), res.Count)
		// the single write carries the state of the whole batch
		agent, _ := s.k.GetAgent(ctx, "a1")
		s.Require().Equal(uint64(3), agent.ActionSeq)
		s.Require().Equal(math.NewInt(60), agent.SpendWindowSpent)
		for seq := uint64(0); seq < 3; seq++ {
			_, found := s.k.GetActionLogEntry(ctx, "a1", seq)
			s.Require().True(found, "seq %d", seq)
		}
	}))

	// the single-message callers still persist the agent
	s.Require().Equal(1, s.agentWrites("a1", func(ctx sdk.Context) {
		_, err := s.msgServer.SubmitAttestedTransfer(ctx, s.transferMsg("a1", r, 10, 0))
		s.Require().NoError(err)
		agent, _ := s.k.GetAgent(ctx, "a1")
		s.Require().Equal(uint64(1), agent.ActionSeq)
	}))
	s.Require().Equal(1, s.agentWrites("a1", func(ctx sdk.Context) {
		_, err := s.msgServer.SubmitAttestedAction(ctx, validMsg(s.T(), ctx, "a1", []byte("p"), 0))
		s.Require().NoError(err)
		agent, _ := s.k.GetAgent(ctx, "a1")
		s.Require().Equal(uint64(1), agent.ActionSeq)
	}))
}

func (s *EscrowTestSuite) encodeBatchTx(n int) []byte {
	msg := &types.MsgSettleAttestedTransferBatch{Submitter: "dym1s", AgentId: "a1"}
	for i := 0; i < n; i++ {
		msg.Vouchers = append(msg.Vouchers, types.AttestedTransferVoucher{Recipient: "dym1r", Amount: math.NewInt(1), Token: "t"})
	}
	b := s.App.TxConfig().NewTxBuilder()
	s.Require().NoError(b.SetMsgs(msg))
	bz, err := s.App.TxConfig().TxEncoder()(b.GetTx())
	s.Require().NoError(err)
	return bz
}

// TestSettleBatch_AppTxDecoderEnforcesCeiling pins the BaseApp wiring: the
// consensus tx decoder rejects an oversized batch before decoding it.
func (s *EscrowTestSuite) TestSettleBatch_AppTxDecoderEnforcesCeiling() {
	tx, err := s.App.TxDecode(s.encodeBatchTx(types.MaxSettleBatchVouchers))
	s.Require().NoError(err)
	batch, ok := tx.GetMsgs()[0].(*types.MsgSettleAttestedTransferBatch)
	s.Require().True(ok)
	s.Require().Len(batch.Vouchers, types.MaxSettleBatchVouchers)

	tx, err = s.App.TxDecode(s.encodeBatchTx(types.MaxSettleBatchVouchers + 1))
	s.Require().ErrorContains(err, "settle batch vouchers exceed 1024")
	s.Require().Nil(tx)
}

// TestSettleBatch_TxServiceDecodeEnforcesCeiling pins the public
// cosmos.tx.v1beta1.Service/TxDecode RPC. The server hands RegisterTxService
// the CLI's own TxConfig, which is not the app's bounded one, so the test
// registers the service with a plain config the same way.
func (s *EscrowTestSuite) TestSettleBatch_TxServiceDecodeEnforcesCeiling() {
	registry := s.App.InterfaceRegistry()
	plain := authtx.NewTxConfig(codec.NewProtoCodec(registry), authtx.DefaultSignModes)
	s.App.RegisterTxService(sdkclient.Context{}.WithTxConfig(plain).WithInterfaceRegistry(registry).WithCodec(s.App.AppCodec()))
	const path = "/cosmos.tx.v1beta1.Service/TxDecode"
	handler := s.App.GRPCQueryRouter().Route(path)
	s.Require().NotNil(handler)

	decode := func(n int) (*txtypes.TxDecodeResponse, error) {
		req, err := (&txtypes.TxDecodeRequest{TxBytes: s.encodeBatchTx(n)}).Marshal()
		s.Require().NoError(err)
		res, err := handler(s.Ctx, &abci.RequestQuery{Path: path, Data: req})
		if err != nil {
			return nil, err
		}
		var out txtypes.TxDecodeResponse
		s.Require().NoError(out.Unmarshal(res.Value))
		return &out, nil
	}

	res, err := decode(types.MaxSettleBatchVouchers)
	s.Require().NoError(err)
	var batch types.MsgSettleAttestedTransferBatch
	s.Require().NoError(batch.Unmarshal(res.Tx.Body.Messages[0].Value))
	s.Require().Len(batch.Vouchers, types.MaxSettleBatchVouchers)

	_, err = decode(types.MaxSettleBatchVouchers + 1)
	s.Require().ErrorContains(err, "settle batch vouchers exceed 1024")
}

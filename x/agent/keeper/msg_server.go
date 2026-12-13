package keeper

import (
	"context"
	"crypto/sha256"
	"fmt"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/dymensionxyz/sdk-utils/utils/uevent"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

type msgServer struct {
	Keeper
}

func NewMsgServerImpl(k Keeper) types.MsgServer {
	return msgServer{Keeper: k}
}

var _ types.MsgServer = msgServer{}

// loadAttestingAgent returns the active agent with any matured pending policy
// promoted, so verification uses the effective policy; the caller's final
// SetAgent persists the promotion in the same write.
func (k msgServer) loadAttestingAgent(ctx sdk.Context, agentID string) (types.Agent, error) {
	agent, found := k.GetAgent(ctx, agentID)
	if !found {
		return types.Agent{}, gerrc.ErrNotFound.Wrapf("agent: %s", agentID)
	}
	if !agent.Active {
		return types.Agent{}, gerrc.ErrFailedPrecondition.Wrapf("agent is not active: %s", agentID)
	}
	agent.PromotePendingPolicy(ctx.BlockHeight())
	// The denylist applies to every attested operation, including transfers.
	if _, err := k.fingerprintNotRevoked(ctx, agent.Policy); err != nil {
		return types.Agent{}, err
	}
	return agent, nil
}

// appendAttested records payload in the action log and persists the agent.
// Shared by attested actions, transfers and validation verdicts so all feed
// the same monotonic log.
func (k msgServer) appendAttested(ctx sdk.Context, agent *types.Agent, payload, payloadHash []byte) error {
	if err := k.recordAttested(ctx, agent, payload, payloadHash); err != nil {
		return err
	}
	return k.persistAgent(ctx, *agent)
}

// recordAttested writes the action log entry for payload at the agent's
// current seq and advances the seq in memory only; the caller persists the
// agent.
func (k msgServer) recordAttested(ctx sdk.Context, agent *types.Agent, payload, payloadHash []byte) error {
	entry := types.ActionLogEntry{
		AgentId:     agent.Id,
		Seq:         agent.ActionSeq,
		Payload:     payload,
		PayloadHash: payloadHash,
		Height:      ctx.BlockHeight(),
		Time:        ctx.BlockTime(),
	}
	if err := k.setActionLogEntry(ctx, entry); err != nil {
		return errorsmod.Wrap(err, "append action log entry")
	}

	agent.ActionSeq++
	agent.LastActionHeight = ctx.BlockHeight()
	return nil
}

func (k msgServer) persistAgent(ctx sdk.Context, agent types.Agent) error {
	if err := k.SetAgent(ctx, agent); err != nil {
		return errorsmod.Wrap(err, "set agent")
	}
	return nil
}

// SubmitAttestedAction verifies a TEE attestation token against the agent's
// policy, bound by a per-action nonce, and appends an immutable entry to the
// agent's action log.
func (k msgServer) SubmitAttestedAction(goCtx context.Context, msg *types.MsgSubmitAttestedAction) (*types.MsgSubmitAttestedActionResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if err := msg.ValidateBasic(); err != nil {
		return nil, errorsmod.Wrap(err, "validate basic")
	}

	params, err := k.GetParams(ctx)
	if err != nil {
		return nil, errorsmod.Wrap(err, "get params")
	}
	if uint64(len(msg.Payload)) > params.MaxActionBytes {
		return nil, gerrc.ErrInvalidArgument.Wrapf("payload exceeds max action bytes: got %d, max %d", len(msg.Payload), params.MaxActionBytes)
	}

	agent, err := k.loadAttestingAgent(ctx, msg.AgentId)
	if err != nil {
		return nil, err
	}

	seq := agent.ActionSeq
	nonce := types.ActionNonce(msg.AgentId, msg.Payload, seq)

	// On any failure the tx rolls back, so no state changes. Replay protection
	// is structural: action_seq below advances, so re-submitting the same
	// (payload, token) re-derives a different nonce and the verifier rejects.
	if err := k.verifier.Verify(ctx, agent.Policy, nonce, msg.Token); err != nil {
		return nil, errorsmod.Wrap(err, "verify attestation")
	}

	payloadHash := sha256.Sum256(msg.Payload)
	if err := k.appendAttested(ctx, &agent, msg.Payload, payloadHash[:]); err != nil {
		return nil, err
	}

	ctx.EventManager().EmitEvent(
		sdk.NewEvent(
			types.EventTypeAttestedAction,
			sdk.NewAttribute(types.AttributeKeyAgentID, msg.AgentId),
			sdk.NewAttribute(types.AttributeKeySeq, fmt.Sprintf("%d", seq)),
			sdk.NewAttribute(types.AttributeKeyPayloadHash, fmt.Sprintf("%x", payloadHash[:])),
			sdk.NewAttribute(types.AttributeKeySubmitter, msg.Submitter),
		),
	)

	return &types.MsgSubmitAttestedActionResponse{Seq: seq}, nil
}

// SubmitAttestedTransfer pays out from the agent's escrow to a recipient,
// authorized by the same TEE attestation + nonce machinery as
// SubmitAttestedAction. The nonce commits to the exact (recipient, denom,
// amount, deadline, memo) in the transfer domain, so the enclave — not the
// submitter — authorizes the payment and fixes how late it may settle.
func (k msgServer) SubmitAttestedTransfer(goCtx context.Context, msg *types.MsgSubmitAttestedTransfer) (*types.MsgSubmitAttestedTransferResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if err := msg.ValidateBasic(); err != nil {
		return nil, errorsmod.Wrap(err, "validate basic")
	}

	params, err := k.GetParams(ctx)
	if err != nil {
		return nil, errorsmod.Wrap(err, "get params")
	}

	agent, err := k.loadAttestingAgent(ctx, msg.AgentId)
	if err != nil {
		return nil, err
	}

	seq, err := k.settleOneTransfer(ctx, &agent, params, msg.Submitter, msg.Recipient, msg.Amount, msg.DeadlineHeight, msg.Memo, msg.Token)
	if err != nil {
		return nil, err
	}
	if err := k.persistAgent(ctx, agent); err != nil {
		return nil, err
	}
	return &types.MsgSubmitAttestedTransferResponse{Seq: seq}, nil
}

// SettleAttestedTransferBatch settles a contiguous run of vouchers, each
// verified exactly as a SubmitAttestedTransfer at the agent's then-current
// seq. A voucher failing anywhere fails the tx, and tx rollback reverts the
// whole batch, so the shared action_seq is never left half-consumed.
func (k msgServer) SettleAttestedTransferBatch(goCtx context.Context, msg *types.MsgSettleAttestedTransferBatch) (*types.MsgSettleAttestedTransferBatchResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if err := msg.ValidateBasic(); err != nil {
		return nil, errorsmod.Wrap(err, "validate basic")
	}

	params, err := k.GetParams(ctx)
	if err != nil {
		return nil, errorsmod.Wrap(err, "get params")
	}
	count := uint64(len(msg.Vouchers))
	if count > params.MaxSettleBatchSize {
		return nil, gerrc.ErrInvalidArgument.Wrapf("vouchers exceed max settle batch size: got %d, max %d", count, params.MaxSettleBatchSize)
	}

	agent, err := k.loadAttestingAgent(ctx, msg.AgentId)
	if err != nil {
		return nil, err
	}

	startSeq := agent.ActionSeq
	for i, v := range msg.Vouchers {
		if _, err := k.settleOneTransfer(ctx, &agent, params, msg.Submitter, v.Recipient, v.Amount, v.DeadlineHeight, v.Memo, v.Token); err != nil {
			return nil, errorsmod.Wrapf(err, "voucher %d", i)
		}
	}
	if err := k.persistAgent(ctx, agent); err != nil {
		return nil, err
	}

	if err := uevent.EmitTypedEvent(ctx, &types.EventAttestedTransferBatch{
		AgentId:   msg.AgentId,
		StartSeq:  startSeq,
		Count:     count,
		Submitter: msg.Submitter,
	}); err != nil {
		return nil, err
	}

	return &types.MsgSettleAttestedTransferBatchResponse{StartSeq: startSeq, Count: count}, nil
}

// settleOneTransfer verifies and pays one attested transfer at the agent's
// current seq and advances the seq and spend window on agent in memory. The
// caller must have loaded agent via loadAttestingAgent and persists it, once
// per message, so a batch writes the agent record a single time. On error,
// state may be partially written; callers rely on tx rollback.
func (k msgServer) settleOneTransfer(
	ctx sdk.Context,
	agent *types.Agent,
	params types.Params,
	submitter, recipientAddr string,
	amount math.Int,
	deadlineHeight uint64,
	memo []byte,
	token string,
) (uint64, error) {
	if !agent.SpendEnabled() {
		return 0, errorsmod.Wrap(types.ErrSpendingDisabled, agent.Id)
	}
	if !agent.SpendRecipientAllowed(recipientAddr) {
		return 0, errorsmod.Wrap(types.ErrRecipientNotAllowed, recipientAddr)
	}

	// Without a deadline, a submitter holding a signed token could settle it
	// at any later height while action_seq stays put.
	height := uint64(ctx.BlockHeight()) //nolint:gosec // block height is never negative
	if deadlineHeight < height {
		return 0, errorsmod.Wrapf(types.ErrTransferDeadlinePassed, "deadline %d, height %d", deadlineHeight, height)
	}
	// subtract rather than add: height+horizon can overflow for a large horizon
	if deadlineHeight-height > params.MaxTransferDeadlineHorizonBlocks {
		return 0, errorsmod.Wrapf(types.ErrTransferDeadlineTooFar, "deadline %d, height %d, max horizon %d", deadlineHeight, height, params.MaxTransferDeadlineHorizonBlocks)
	}

	seq := agent.ActionSeq
	payload := types.AttestedTransferBytes(recipientAddr, agent.SpendDenom, amount, deadlineHeight, memo)
	// Bound the stored log entry, not just the memo: the payload is what the
	// log persists. The mandatory deadline is not counted, so it does not eat
	// into the memo capacity transfers had before deadlines existed.
	if size := len(payload) - types.TransferDeadlineBytes; uint64(size) > params.MaxActionBytes { //nolint:gosec // payload always holds the deadline, so size is never negative
		return 0, gerrc.ErrInvalidArgument.Wrapf("transfer payload exceeds max action bytes: got %d, max %d", size, params.MaxActionBytes)
	}
	nonce := types.TransferNonce(agent.Id, payload, seq)

	// Replay protection is structural, as in SubmitAttestedAction: action_seq
	// below advances, so re-submitting the same transfer re-derives a
	// different nonce.
	if err := k.verifier.Verify(ctx, agent.Policy, nonce, token); err != nil {
		return 0, errorsmod.Wrap(err, "verify attestation")
	}

	if !agent.SpendAllows(height, amount) {
		return 0, errorsmod.Wrapf(types.ErrSpendBudgetExceeded, "amount %s, remaining %s", amount, agent.RemainingWindowBudget(height))
	}
	recipient := sdk.MustAccAddressFromBech32(recipientAddr)
	// The per-recipient cap runs in addition to the aggregate budget, never
	// instead of it. Unconfigured agents skip the store read entirely. Each
	// voucher of a batch reads the record the previous one wrote, so a batch
	// accumulates against the same cap.
	enforceRecipientCap := agent.RecipientSpendEnforced()
	var recipientSpend types.RecipientSpendWindow
	if enforceRecipientCap {
		var err error
		recipientSpend, err = k.getRecipientSpend(ctx, agent.Id, recipient)
		if err != nil {
			return 0, errorsmod.Wrap(err, "get recipient spend")
		}
		if !agent.RecipientSpendAllows(recipientSpend, height, amount) {
			return 0, errorsmod.Wrapf(types.ErrRecipientBudgetExceeded, "amount %s, recipient remaining %s", amount, agent.RemainingRecipientBudget(recipientSpend, height))
		}
	}

	payout := sdk.NewCoins(sdk.NewCoin(agent.SpendDenom, amount))
	balance, negative := k.GetEscrowBalance(ctx, agent.Id).SafeSub(payout...)
	if negative {
		return 0, errorsmod.Wrap(types.ErrInsufficientEscrow, payout.String())
	}
	if err := k.setEscrowBalance(ctx, agent.Id, balance); err != nil {
		return 0, errorsmod.Wrap(err, "set escrow balance")
	}
	if err := k.bankKeeper.SendCoinsFromModuleToAccount(ctx, types.ModuleName, recipient, payout); err != nil {
		return 0, errorsmod.Wrap(err, "send coins to recipient")
	}

	agent.RecordSpend(height, amount)
	if enforceRecipientCap {
		if err := k.setRecipientSpend(ctx, agent.Id, recipient, agent.RecordRecipientSpend(recipientSpend, height, amount)); err != nil {
			return 0, errorsmod.Wrap(err, "set recipient spend")
		}
	}
	payloadHash := sha256.Sum256(payload)
	if err := k.recordAttested(ctx, agent, payload, payloadHash[:]); err != nil {
		return 0, err
	}

	if err := uevent.EmitTypedEvent(ctx, &types.EventAttestedTransfer{
		AgentId:        agent.Id,
		Seq:            seq,
		Recipient:      recipientAddr,
		Amount:         sdk.NewCoin(agent.SpendDenom, amount),
		Submitter:      submitter,
		DeadlineHeight: deadlineHeight,
	}); err != nil {
		return 0, err
	}
	return seq, nil
}

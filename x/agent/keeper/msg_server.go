package keeper

import (
	"context"
	"crypto/sha256"
	"fmt"

	errorsmod "cosmossdk.io/errors"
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

// appendAttested writes the action log entry for payload at the agent's
// current seq, advances the seq and persists the agent. Shared by attested
// actions, transfers and validation verdicts so all feed the same monotonic
// log.
func (k msgServer) appendAttested(ctx sdk.Context, agent *types.Agent, payload, payloadHash []byte) error {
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
	if err := k.SetAgent(ctx, *agent); err != nil {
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
	if !agent.SpendEnabled() {
		return nil, errorsmod.Wrap(types.ErrSpendingDisabled, msg.AgentId)
	}
	if !agent.SpendRecipientAllowed(msg.Recipient) {
		return nil, errorsmod.Wrap(types.ErrRecipientNotAllowed, msg.Recipient)
	}

	// Without a deadline, a submitter holding a signed token could settle it
	// at any later height while action_seq stays put.
	height := uint64(ctx.BlockHeight()) //nolint:gosec // block height is never negative
	if msg.DeadlineHeight < height {
		return nil, errorsmod.Wrapf(types.ErrTransferDeadlinePassed, "deadline %d, height %d", msg.DeadlineHeight, height)
	}
	// subtract rather than add: height+horizon can overflow for a large horizon
	if msg.DeadlineHeight-height > params.MaxTransferDeadlineHorizonBlocks {
		return nil, errorsmod.Wrapf(types.ErrTransferDeadlineTooFar, "deadline %d, height %d, max horizon %d", msg.DeadlineHeight, height, params.MaxTransferDeadlineHorizonBlocks)
	}

	seq := agent.ActionSeq
	payload := types.AttestedTransferBytes(msg.Recipient, agent.SpendDenom, msg.Amount, msg.DeadlineHeight, msg.Memo)
	// Bound the stored log entry, not just the memo: the payload is what the
	// log persists. The mandatory deadline is not counted, so it does not eat
	// into the memo capacity transfers had before deadlines existed.
	if size := len(payload) - types.TransferDeadlineBytes; uint64(size) > params.MaxActionBytes { //nolint:gosec // payload always holds the deadline, so size is never negative
		return nil, gerrc.ErrInvalidArgument.Wrapf("transfer payload exceeds max action bytes: got %d, max %d", size, params.MaxActionBytes)
	}
	nonce := types.TransferNonce(msg.AgentId, payload, seq)

	// On any failure the tx rolls back, so no state changes. Replay protection
	// is structural, as in SubmitAttestedAction: action_seq below advances, so
	// re-submitting the same transfer re-derives a different nonce.
	if err := k.verifier.Verify(ctx, agent.Policy, nonce, msg.Token); err != nil {
		return nil, errorsmod.Wrap(err, "verify attestation")
	}

	if !agent.SpendAllows(height, msg.Amount) {
		return nil, errorsmod.Wrapf(types.ErrSpendBudgetExceeded, "amount %s, remaining %s", msg.Amount, agent.RemainingWindowBudget(height))
	}
	recipient := sdk.MustAccAddressFromBech32(msg.Recipient)
	// The per-recipient cap runs in addition to the aggregate budget, never
	// instead of it. Unconfigured agents skip the store read entirely.
	enforceRecipientCap := agent.RecipientSpendEnforced()
	var recipientSpend types.RecipientSpendWindow
	if enforceRecipientCap {
		recipientSpend, err = k.getRecipientSpend(ctx, msg.AgentId, recipient)
		if err != nil {
			return nil, errorsmod.Wrap(err, "get recipient spend")
		}
		if !agent.RecipientSpendAllows(recipientSpend, height, msg.Amount) {
			return nil, errorsmod.Wrapf(types.ErrRecipientBudgetExceeded, "amount %s, recipient remaining %s", msg.Amount, agent.RemainingRecipientBudget(recipientSpend, height))
		}
	}

	payout := sdk.NewCoins(sdk.NewCoin(agent.SpendDenom, msg.Amount))
	balance, negative := k.GetEscrowBalance(ctx, msg.AgentId).SafeSub(payout...)
	if negative {
		return nil, errorsmod.Wrap(types.ErrInsufficientEscrow, payout.String())
	}
	if err := k.setEscrowBalance(ctx, msg.AgentId, balance); err != nil {
		return nil, errorsmod.Wrap(err, "set escrow balance")
	}
	if err := k.bankKeeper.SendCoinsFromModuleToAccount(ctx, types.ModuleName, recipient, payout); err != nil {
		return nil, errorsmod.Wrap(err, "send coins to recipient")
	}

	agent.RecordSpend(height, msg.Amount)
	if enforceRecipientCap {
		if err := k.setRecipientSpend(ctx, msg.AgentId, recipient, agent.RecordRecipientSpend(recipientSpend, height, msg.Amount)); err != nil {
			return nil, errorsmod.Wrap(err, "set recipient spend")
		}
	}
	payloadHash := sha256.Sum256(payload)
	if err := k.appendAttested(ctx, &agent, payload, payloadHash[:]); err != nil {
		return nil, err
	}

	if err := uevent.EmitTypedEvent(ctx, &types.EventAttestedTransfer{
		AgentId:        msg.AgentId,
		Seq:            seq,
		Recipient:      msg.Recipient,
		Amount:         sdk.NewCoin(agent.SpendDenom, msg.Amount),
		Submitter:      msg.Submitter,
		DeadlineHeight: msg.DeadlineHeight,
	}); err != nil {
		return nil, err
	}

	return &types.MsgSubmitAttestedTransferResponse{Seq: seq}, nil
}

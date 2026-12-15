package ante

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	govtypesv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/cosmos-sdk/x/group"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

var _ sdk.AnteDecorator = &InnerDecorator{}

// InnerCallback is a function that will be called for each leaf message in a transaction
// The interface is similar to sdk.AnteDecorator.AnteHandle, but for inner messages
type InnerCallback func(ctx sdk.Context, msg sdk.Msg, simulate bool, depth int) (sdk.Context, error)

// InnerDecorator applies a list of InnerDecoratorFuncs to all leaf messages in a transaction
// (recursively traversing wrappers like MsgExec, MsgSubmitProposal, etc.)
type InnerDecorator struct {
	gate      activation.Gate
	callbacks []InnerCallback
}

// NewInnerDecorator constructs an InnerDecorator with the given list of decorator functions
func NewInnerDecorator(gate activation.Gate, callbacks ...InnerCallback) *InnerDecorator {
	return &InnerDecorator{gate: gate, callbacks: callbacks}
}

// AnteHandle implements sdk.AnteDecorator
func (id InnerDecorator) AnteHandle(
	ctx sdk.Context,
	tx sdk.Tx,
	simulate bool,
	next sdk.AnteHandler,
) (sdk.Context, error) {
	msgs := tx.GetMsgs()
	ctx, err := id.handleMsgs(ctx, msgs, simulate, 0, false)
	if err != nil {
		return ctx, err
	}
	return next(ctx, tx, simulate)
}

// handleMsgs recursively traverses messages, applying decorators to all leaf messages
func (id InnerDecorator) handleMsgs(ctx sdk.Context, msgs []sdk.Msg, simulate bool, depth int, inProposal bool) (sdk.Context, error) {
	var err error
	for _, msg := range msgs {
		ctx, err = id.handleMsg(ctx, msg, simulate, depth, inProposal)
		if err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// inProposal reports whether any ancestor of msg is a gov or group proposal.
func (id InnerDecorator) handleMsg(ctx sdk.Context, msg sdk.Msg, simulate bool, depth int, inProposal bool) (sdk.Context, error) {
	if depth >= maxInnerDepth {
		return ctx, fmt.Errorf("found more nested msgs than permitted. limit is : %d", maxInnerDepth)
	}

	var (
		err   error
		inner []sdk.Msg
	)

	innerInProposal := inProposal

	switch m := msg.(type) {
	case *authz.MsgExec:
		inner, err = m.GetMessages()
	case *govtypesv1.MsgSubmitProposal:
		inner, err = m.GetMsgs()
		innerInProposal = true
	case *group.MsgSubmitProposal:
		inner, err = m.GetMsgs()
		innerInProposal = true
	default:
	}

	if err != nil {
		return ctx, err
	}

	if len(inner) > 0 {
		// Not a leaf, recurse
		return id.handleMsgs(ctx, inner, simulate, depth+1, innerInProposal)
	}

	// A msg in a proposal runs with no ante handler: gov runs it in a later end block, group at a later exec, or
	// never. Validating a relay msg here therefore proves nothing, and the side effects of doing so (a recorded
	// proof height, a recorded signer) are attributed to a packet which this tx never relays. A group proposal with
	// EXEC_TRY does run in this tx, and is rejected too rather than special cased. The gate is read last so that a
	// tx which carries no such msg does not touch the store at all.
	if inProposal && isIBCRelayMsg(msg) && id.gate.IsActive(ctx) {
		return ctx, errorsmod.Wrapf(gerrc.ErrInvalidArgument,
			"ibc relay msg cannot be put in a proposal: %s", sdk.MsgTypeURL(msg))
	}

	// Leaf message: apply all callbacks
	for _, cb := range id.callbacks {
		ctx, err = cb(ctx, msg, simulate, depth)
		if err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

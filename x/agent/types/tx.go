package types

import (
	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
)

func (m *MsgSubmitAttestedAction) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Submitter); err != nil {
		return gerrc.ErrInvalidArgument.Wrap("submitter")
	}
	if m.AgentId == "" {
		return gerrc.ErrInvalidArgument.Wrap("agent id is required")
	}
	if m.Token == "" {
		return gerrc.ErrInvalidArgument.Wrap("token is required")
	}
	return nil
}

// MaxSettleBatchVouchers is an absolute ceiling on a batch's vouchers,
// independent of params, so decoding and stateless validation stay cheap.
const MaxSettleBatchVouchers = 1024

func (m *MsgSubmitAttestedTransfer) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Submitter); err != nil {
		return gerrc.ErrInvalidArgument.Wrap("submitter")
	}
	if m.AgentId == "" {
		return gerrc.ErrInvalidArgument.Wrap("agent id is required")
	}
	return validateTransfer(m.Recipient, m.Amount, m.DeadlineHeight, m.Token)
}

func (m *MsgSettleAttestedTransferBatch) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Submitter); err != nil {
		return gerrc.ErrInvalidArgument.Wrap("submitter")
	}
	if m.AgentId == "" {
		return gerrc.ErrInvalidArgument.Wrap("agent id is required")
	}
	if len(m.Vouchers) == 0 || len(m.Vouchers) > MaxSettleBatchVouchers {
		return gerrc.ErrInvalidArgument.Wrapf("vouchers: got %d, want 1..%d", len(m.Vouchers), MaxSettleBatchVouchers)
	}
	for i, v := range m.Vouchers {
		if err := validateTransfer(v.Recipient, v.Amount, v.DeadlineHeight, v.Token); err != nil {
			return errorsmod.Wrapf(err, "voucher %d", i)
		}
	}
	return nil
}

func validateTransfer(recipient string, amount math.Int, deadlineHeight uint64, token string) error {
	if _, err := sdk.AccAddressFromBech32(recipient); err != nil {
		return gerrc.ErrInvalidArgument.Wrap("recipient")
	}
	if amount.IsNil() || !amount.IsPositive() {
		return gerrc.ErrInvalidArgument.Wrap("amount must be positive")
	}
	if deadlineHeight == 0 {
		return gerrc.ErrInvalidArgument.Wrap("deadline height is required")
	}
	if token == "" {
		return gerrc.ErrInvalidArgument.Wrap("token is required")
	}
	return nil
}

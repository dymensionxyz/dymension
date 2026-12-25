package types_test

import (
	"strings"
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func TestMsgUpdateAgentSpendPolicyValidateBasic_RecipientAllowlist(t *testing.T) {
	_, _, owner := testdata.KeyTestPubAddr()
	_, _, recipient := testdata.KeyTestPubAddr()

	tests := []struct {
		name      string
		allowlist []string
		wantErr   bool
	}{
		{name: "empty is unrestricted"},
		{name: "valid recipient", allowlist: []string{recipient.String()}},
		{name: "invalid recipient", allowlist: []string{"invalid"}, wantErr: true},
		{name: "duplicate recipient", allowlist: []string{recipient.String(), recipient.String()}, wantErr: true},
		{name: "equivalent case recipient", allowlist: []string{recipient.String(), strings.ToUpper(recipient.String())}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := types.NewMsgUpdateAgentSpendPolicy(owner.String(), "a1", "adym", math.NewInt(100), 10)
			msg.RecipientAllowlist = tc.allowlist
			err := msg.ValidateBasic()
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestMsgUpdateAgentSpendPolicyValidateBasic_RecipientCap(t *testing.T) {
	_, _, owner := testdata.KeyTestPubAddr()
	_, _, recipient := testdata.KeyTestPubAddr()

	tests := []struct {
		name      string
		denom     string
		limit     math.Int
		window    uint64
		cap       math.Int
		allowlist []string
		wantErr   bool
	}{
		{name: "unset is disabled", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.Int{}},
		{name: "zero is disabled without allowlist", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.ZeroInt()},
		{name: "cap with allowlist", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.NewInt(40), allowlist: []string{recipient.String()}},
		{name: "cap equal to aggregate", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.NewInt(100), allowlist: []string{recipient.String()}},
		{name: "cap without allowlist", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.NewInt(40), wantErr: true},
		{name: "cap above aggregate", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.NewInt(101), allowlist: []string{recipient.String()}, wantErr: true},
		{name: "negative cap", denom: "adym", limit: math.NewInt(100), window: 10, cap: math.NewInt(-1), allowlist: []string{recipient.String()}, wantErr: true},
		{name: "cap with spending disabled", limit: math.ZeroInt(), cap: math.NewInt(1), allowlist: []string{recipient.String()}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := types.NewMsgUpdateAgentSpendPolicy(owner.String(), "a1", tc.denom, tc.limit, tc.window)
			msg.RecipientAllowlist = tc.allowlist
			msg.SpendLimitPerRecipientPerWindow = tc.cap
			err := msg.ValidateBasic()
			if tc.wantErr {
				require.ErrorIs(t, err, types.ErrInvalidSpendPolicy)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestMsgSettleAttestedTransferBatchValidateBasic(t *testing.T) {
	_, _, submitter := testdata.KeyTestPubAddr()
	_, _, recipient := testdata.KeyTestPubAddr()
	voucher := func() types.AttestedTransferVoucher {
		return types.AttestedTransferVoucher{Recipient: recipient.String(), Amount: math.NewInt(1), Memo: []byte("m"), Token: "t", DeadlineHeight: 1}
	}
	vouchers := func(n int) []types.AttestedTransferVoucher {
		out := make([]types.AttestedTransferVoucher, n)
		for i := range out {
			out[i] = voucher()
		}
		return out
	}

	tests := []struct {
		name    string
		mutate  func(*types.MsgSettleAttestedTransferBatch)
		wantErr string
	}{
		{name: "valid single voucher"},
		{name: "valid at absolute ceiling", mutate: func(m *types.MsgSettleAttestedTransferBatch) {
			m.Vouchers = vouchers(types.MaxSettleBatchVouchers)
		}},
		{name: "invalid submitter", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Submitter = "bad" }, wantErr: "submitter"},
		{name: "empty agent id", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.AgentId = "" }, wantErr: "agent id"},
		{name: "no vouchers", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers = nil }, wantErr: "vouchers"},
		{name: "above absolute ceiling", mutate: func(m *types.MsgSettleAttestedTransferBatch) {
			m.Vouchers = vouchers(types.MaxSettleBatchVouchers + 1)
		}, wantErr: "vouchers"},
		{name: "invalid recipient", mutate: func(m *types.MsgSettleAttestedTransferBatch) {
			m.Vouchers = append(m.Vouchers, voucher())
			m.Vouchers[1].Recipient = "bad"
		}, wantErr: "voucher 1: recipient"},
		{name: "zero amount", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers[0].Amount = math.ZeroInt() }, wantErr: "amount"},
		{name: "nil amount", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers[0].Amount = math.Int{} }, wantErr: "amount"},
		{name: "negative amount", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers[0].Amount = math.NewInt(-1) }, wantErr: "amount"},
		{name: "zero deadline", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers[0].DeadlineHeight = 0 }, wantErr: "deadline height"},
		{name: "empty token", mutate: func(m *types.MsgSettleAttestedTransferBatch) { m.Vouchers[0].Token = "" }, wantErr: "token"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := &types.MsgSettleAttestedTransferBatch{Submitter: submitter.String(), AgentId: "a1", Vouchers: vouchers(1)}
			if tc.mutate != nil {
				tc.mutate(msg)
			}
			err := msg.ValidateBasic()
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}
}

func TestMsgSubmitAttestedTransferValidateBasic_DeadlineRequired(t *testing.T) {
	_, _, addr := testdata.KeyTestPubAddr()
	msg := types.MsgSubmitAttestedTransfer{
		Submitter: addr.String(), AgentId: "a1", Recipient: addr.String(),
		Amount: math.NewInt(1), Token: "t", DeadlineHeight: 1,
	}
	require.NoError(t, msg.ValidateBasic())
	msg.DeadlineHeight = 0
	require.Error(t, msg.ValidateBasic())
}

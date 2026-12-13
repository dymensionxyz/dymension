package cli

import (
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestUpdateAgentSpendPolicyCommand(t *testing.T) {
	_, _, first := testdata.KeyTestPubAddr()
	_, _, second := testdata.KeyTestPubAddr()

	t.Run("requires explicit recipient allowlist", func(t *testing.T) {
		cmd := CmdUpdateAgentSpendPolicy()
		require.NoError(t, cmd.Args(cmd, []string{"agent-1", "adym", "100", "10", first.String()}))
		require.Error(t, cmd.Args(cmd, []string{"agent-1", "adym", "100", "10"}))
	})

	t.Run("constructs recipient allowlist", func(t *testing.T) {
		msg, err := newMsgUpdateAgentSpendPolicy(
			"dym1owner",
			[]string{"agent-1", "adym", "100", "10", first.String() + "," + second.String()},
			"0",
		)
		require.NoError(t, err)
		require.Equal(t, []string{first.String(), second.String()}, msg.RecipientAllowlist)
	})

	t.Run("empty recipient allowlist is explicit unrestricted policy", func(t *testing.T) {
		msg, err := newMsgUpdateAgentSpendPolicy("dym1owner", []string{"agent-1", "adym", "100", "10", ""}, "0")
		require.NoError(t, err)
		require.Empty(t, msg.RecipientAllowlist)
	})

	t.Run("per-recipient limit flag defaults to disabled", func(t *testing.T) {
		cmd := CmdUpdateAgentSpendPolicy()
		v, err := cmd.Flags().GetString("spend-limit-per-recipient-per-window")
		require.NoError(t, err)
		msg, err := newMsgUpdateAgentSpendPolicy("dym1owner", []string{"agent-1", "adym", "100", "10", first.String()}, v)
		require.NoError(t, err)
		require.True(t, msg.SpendLimitPerRecipientPerWindow.IsZero())
	})

	t.Run("constructs per-recipient limit", func(t *testing.T) {
		msg, err := newMsgUpdateAgentSpendPolicy("dym1owner", []string{"agent-1", "adym", "100", "10", first.String()}, "40")
		require.NoError(t, err)
		require.True(t, math.NewInt(40).Equal(msg.SpendLimitPerRecipientPerWindow))
	})

	t.Run("rejects invalid per-recipient limit", func(t *testing.T) {
		_, err := newMsgUpdateAgentSpendPolicy("dym1owner", []string{"agent-1", "adym", "100", "10", first.String()}, "forty")
		require.ErrorContains(t, err, "per recipient")
	})
}

func TestSubmitAttestedTransferCommand(t *testing.T) {
	t.Run("registered with exact arguments", func(t *testing.T) {
		cmd, _, err := GetTxCmd().Find([]string{"submit-attested-transfer"})
		require.NoError(t, err)
		require.Equal(t, "submit-attested-transfer", cmd.Name())
		require.NoError(t, cmd.Args(cmd, []string{"agent-1", "dym1recipient", "42", "invoice-7", "token"}))
		require.Error(t, cmd.Args(cmd, []string{"agent-1", "dym1recipient", "42", "invoice-7"}))
		require.Error(t, cmd.Args(cmd, []string{"agent-1", "dym1recipient", "42", "invoice-7", "token", "extra"}))
		require.Equal(t, []string{"true"}, cmd.Flag(FlagDeadlineHeight).Annotations[cobra.BashCompOneRequiredFlag])
	})

	t.Run("constructs message from arguments", func(t *testing.T) {
		msg, err := newMsgSubmitAttestedTransfer(
			"dym1submitter",
			[]string{"agent-1", "dym1recipient", "42", "invoice-7", "attestation-token"},
			99,
		)
		require.NoError(t, err)
		require.Equal(t, "dym1submitter", msg.Submitter)
		require.Equal(t, "agent-1", msg.AgentId)
		require.Equal(t, "dym1recipient", msg.Recipient)
		require.True(t, math.NewInt(42).Equal(msg.Amount))
		require.Equal(t, []byte("invoice-7"), msg.Memo)
		require.Equal(t, "attestation-token", msg.Token)
		require.Equal(t, uint64(99), msg.DeadlineHeight)
	})

	t.Run("rejects invalid amount", func(t *testing.T) {
		_, err := newMsgSubmitAttestedTransfer(
			"dym1submitter",
			[]string{"agent-1", "dym1recipient", "not-an-integer", "memo", "token"},
			99,
		)
		require.ErrorContains(t, err, "amount")
	})
}

func TestSettleAttestedTransferBatchCommand(t *testing.T) {
	t.Run("registered with exact arguments", func(t *testing.T) {
		cmd, _, err := GetTxCmd().Find([]string{"settle-attested-transfer-batch"})
		require.NoError(t, err)
		require.Equal(t, "settle-attested-transfer-batch", cmd.Name())
		require.NoError(t, cmd.Args(cmd, []string{"agent-1", "vouchers.json"}))
		require.Error(t, cmd.Args(cmd, []string{"agent-1"}))
		require.Error(t, cmd.Args(cmd, []string{"agent-1", "vouchers.json", "extra"}))
	})

	t.Run("constructs message from vouchers file in order", func(t *testing.T) {
		msg, err := newMsgSettleAttestedTransferBatch("dym1submitter", "agent-1", []byte(`[
			{"recipient":"dym1a","amount":"42","deadline_height":120,"memo":"invoice-7","token":"tok-0"},
			{"recipient":"dym1b","amount":"7","memo":"","token":"tok-1"}
		]`))
		require.NoError(t, err)
		require.Equal(t, "dym1submitter", msg.Submitter)
		require.Equal(t, "agent-1", msg.AgentId)
		require.Len(t, msg.Vouchers, 2)
		require.Equal(t, "dym1a", msg.Vouchers[0].Recipient)
		require.True(t, math.NewInt(42).Equal(msg.Vouchers[0].Amount))
		require.Equal(t, []byte("invoice-7"), msg.Vouchers[0].Memo)
		require.Equal(t, "tok-0", msg.Vouchers[0].Token)
		require.Equal(t, uint64(120), msg.Vouchers[0].DeadlineHeight)
		require.Equal(t, "dym1b", msg.Vouchers[1].Recipient)
		require.Equal(t, "tok-1", msg.Vouchers[1].Token)
	})

	t.Run("rejects invalid amount", func(t *testing.T) {
		_, err := newMsgSettleAttestedTransferBatch("dym1submitter", "agent-1",
			[]byte(`[{"recipient":"dym1a","amount":"x","memo":"","token":"t"}]`))
		require.ErrorContains(t, err, "voucher 0: amount")
	})

	t.Run("rejects malformed file", func(t *testing.T) {
		_, err := newMsgSettleAttestedTransferBatch("dym1submitter", "agent-1", []byte(`{`))
		require.ErrorContains(t, err, "vouchers file")
	})
}

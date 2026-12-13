package cli

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/spf13/cobra"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func CmdFundAgentEscrow() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fund-escrow [agent-id] [amount]",
		Short: "Deposit funds into an agent's escrow (anyone may fund)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			amount, err := sdk.ParseCoinsNormalized(args[1])
			if err != nil {
				return err
			}

			msg := types.NewMsgFundAgentEscrow(clientCtx.GetFromAddress().String(), args[0], amount)
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

func CmdWithdrawAgentEscrow() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "withdraw-escrow [agent-id] [amount]",
		Short: "Withdraw funds from an agent's escrow (owner only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			amount, err := sdk.ParseCoinsNormalized(args[1])
			if err != nil {
				return err
			}

			msg := types.NewMsgWithdrawAgentEscrow(clientCtx.GetFromAddress().String(), args[0], amount)
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

const flagSpendLimitPerRecipientPerWindow = "spend-limit-per-recipient-per-window"

func CmdUpdateAgentSpendPolicy() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update-spend-policy [agent-id] [spend-denom] [spend-limit-per-window] [spend-window-blocks] [recipient-allowlist]",
		Short: "Set an agent's spend policy (owner only, effective immediately)",
		Long:  "Set an agent's spend policy. Pass recipient-allowlist as comma-separated addresses, or '' for unrestricted spending. Pass an empty spend-denom ('') with limit 0 and window 0 to disable spending.",
		Args:  cobra.ExactArgs(5),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			perRecipient, err := cmd.Flags().GetString(flagSpendLimitPerRecipientPerWindow)
			if err != nil {
				return err
			}
			msg, err := newMsgUpdateAgentSpendPolicy(clientCtx.GetFromAddress().String(), args, perRecipient)
			if err != nil {
				return err
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	cmd.Flags().String(flagSpendLimitPerRecipientPerWindow, "0", "max any single recipient may receive per window; 0 disables, a positive value requires a recipient allowlist")
	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

func newMsgUpdateAgentSpendPolicy(owner string, args []string, perRecipient string) (*types.MsgUpdateAgentSpendPolicy, error) {
	limit, ok := math.NewIntFromString(args[2])
	if !ok {
		return nil, gerrc.ErrInvalidArgument.Wrap("spend limit per window")
	}
	limitPerRecipient, ok := math.NewIntFromString(perRecipient)
	if !ok {
		return nil, gerrc.ErrInvalidArgument.Wrap("spend limit per recipient per window")
	}
	windowBlocks, err := strconv.ParseUint(args[3], 10, 64)
	if err != nil {
		return nil, err
	}
	msg := types.NewMsgUpdateAgentSpendPolicy(owner, args[0], args[1], limit, windowBlocks)
	msg.SpendLimitPerRecipientPerWindow = limitPerRecipient
	if args[4] != "" {
		msg.RecipientAllowlist = strings.Split(args[4], ",")
	}
	return msg, nil
}

const FlagDeadlineHeight = "deadline-height"

func CmdSubmitAttestedTransfer() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "submit-attested-transfer [agent-id] [recipient] [amount] [memo] [token]",
		Short: "Submit an enclave-attested transfer from an agent's escrow",
		Args:  cobra.ExactArgs(5),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			deadlineHeight, err := cmd.Flags().GetUint64(FlagDeadlineHeight)
			if err != nil {
				return err
			}
			msg, err := newMsgSubmitAttestedTransfer(clientCtx.GetFromAddress().String(), args, deadlineHeight)
			if err != nil {
				return err
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	cmd.Flags().Uint64(FlagDeadlineHeight, 0, "Enclave-signed last block height at which the transfer may settle")
	_ = cmd.MarkFlagRequired(FlagDeadlineHeight)
	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

func newMsgSubmitAttestedTransfer(submitter string, args []string, deadlineHeight uint64) (*types.MsgSubmitAttestedTransfer, error) {
	amount, ok := math.NewIntFromString(args[2])
	if !ok {
		return nil, gerrc.ErrInvalidArgument.Wrap("amount")
	}
	return &types.MsgSubmitAttestedTransfer{
		Submitter:      submitter,
		AgentId:        args[0],
		Recipient:      args[1],
		Amount:         amount,
		Memo:           []byte(args[3]),
		Token:          args[4],
		DeadlineHeight: deadlineHeight,
	}, nil
}

func CmdSettleAttestedTransferBatch() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settle-attested-transfer-batch [agent-id] [vouchers-file]",
		Short: "Settle a contiguous run of enclave-attested transfer vouchers from an agent's escrow",
		Long: `Settle vouchers attested for the agent's current action seq onward, all or nothing.
vouchers-file is a JSON array in seq order: [{"recipient":"dym1...","amount":"42","deadline_height":1200,"memo":"invoice-7","token":"..."}]`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			bz, err := os.ReadFile(args[1])
			if err != nil {
				return err
			}
			msg, err := newMsgSettleAttestedTransferBatch(clientCtx.GetFromAddress().String(), args[0], bz)
			if err != nil {
				return err
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

func newMsgSettleAttestedTransferBatch(submitter, agentID string, vouchersJSON []byte) (*types.MsgSettleAttestedTransferBatch, error) {
	var vouchers []struct {
		Recipient      string `json:"recipient"`
		Amount         string `json:"amount"`
		DeadlineHeight uint64 `json:"deadline_height"`
		Memo           string `json:"memo"`
		Token          string `json:"token"`
	}
	if err := json.Unmarshal(vouchersJSON, &vouchers); err != nil {
		return nil, gerrc.ErrInvalidArgument.Wrapf("vouchers file: %s", err)
	}
	msg := &types.MsgSettleAttestedTransferBatch{Submitter: submitter, AgentId: agentID}
	for i, v := range vouchers {
		amount, ok := math.NewIntFromString(v.Amount)
		if !ok {
			return nil, gerrc.ErrInvalidArgument.Wrapf("voucher %d: amount", i)
		}
		msg.Vouchers = append(msg.Vouchers, types.AttestedTransferVoucher{
			Recipient:      v.Recipient,
			Amount:         amount,
			DeadlineHeight: v.DeadlineHeight,
			Memo:           []byte(v.Memo),
			Token:          v.Token,
		})
	}
	return msg, nil
}

package cli

import (
	"fmt"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/spf13/cobra"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func GetTxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                        types.ModuleName,
		Short:                      fmt.Sprintf("%s transactions subcommands", types.ModuleName),
		DisableFlagParsing:         true,
		SuggestionsMinimumDistance: 2,
		RunE:                       client.ValidateCmd,
	}

	cmd.AddCommand(CmdRegisterAgent())
	cmd.AddCommand(CmdDeactivateAgent())
	cmd.AddCommand(CmdUpdateAgentPolicy())
	cmd.AddCommand(CmdFundAgentEscrow())
	cmd.AddCommand(CmdWithdrawAgentEscrow())
	cmd.AddCommand(CmdUpdateAgentSpendPolicy())
	cmd.AddCommand(CmdSubmitAttestedTransfer())
	cmd.AddCommand(CmdSettleAttestedTransferBatch())
	cmd.AddCommand(CmdRevokePolicy())
	cmd.AddCommand(CmdUnrevokePolicy())
	cmd.AddCommand(CmdSubmitFeedback())
	cmd.AddCommand(CmdRevokeFeedback())
	cmd.AddCommand(CmdRequestValidation())
	cmd.AddCommand(CmdRespondValidation())
	cmd.AddCommand(CmdRespondValidationAttested())
	cmd.AddCommand(CmdReclaimValidationBounty())

	return cmd
}

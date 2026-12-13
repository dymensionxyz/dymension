package ante

import (
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
)

var _ sdk.AnteDecorator = TxTimeoutHeightDecorator{}

// TxTimeoutHeightDecorator wraps the SDK decorator, whose check compares against the last committed
// height in CheckTx. A tx with timeout height == last committed height would be admitted to the mempool
// but fail ante in the next block without paying fees, allowing free block censorship (GHSA-m5cv-cwvp-25hg).
type TxTimeoutHeightDecorator struct{}

func NewTxTimeoutHeightDecorator() TxTimeoutHeightDecorator {
	return TxTimeoutHeightDecorator{}
}

func (TxTimeoutHeightDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	timeoutTx, ok := tx.(ante.TxWithTimeoutHeight)
	if ok && ctx.IsCheckTx() && !simulate {
		timeoutHeight := timeoutTx.GetTimeoutHeight()
		if timeoutHeight > 0 && timeoutHeight <= uint64(ctx.BlockHeight()) { //nolint:gosec // block height is never negative
			return ctx, errorsmod.Wrapf(
				sdkerrors.ErrTxTimeoutHeight, "tx expires before next block: last committed height: %d, timeout height: %d", ctx.BlockHeight(), timeoutHeight,
			)
		}
	}
	return ante.NewTxTimeoutHeightDecorator().AnteHandle(ctx, tx, simulate, next)
}

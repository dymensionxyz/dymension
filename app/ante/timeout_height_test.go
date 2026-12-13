package ante_test

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/dymensionxyz/dymension/v3/app/ante"
)

type mockTimeoutTx struct {
	mockTx
	timeoutHeight uint64
}

func (tx *mockTimeoutTx) GetTimeoutHeight() uint64 {
	return tx.timeoutHeight
}

func (suite *AnteTestSuite) TestTxTimeoutHeightDecorator() {
	suite.SetupTestCheckTx(false)

	const height = 10
	decorator := ante.NewTxTimeoutHeightDecorator()
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, nil }

	testCases := []struct {
		name          string
		checkTx       bool
		reCheckTx     bool
		simulate      bool
		timeoutHeight uint64
		expectErr     bool
	}{
		{name: "check: no timeout", checkTx: true, timeoutHeight: 0},
		{name: "check: timeout before last committed height", checkTx: true, timeoutHeight: height - 1, expectErr: true},
		{name: "check: timeout at last committed height", checkTx: true, timeoutHeight: height, expectErr: true},
		{name: "check: timeout at next height", checkTx: true, timeoutHeight: height + 1},
		{name: "recheck: timeout at last committed height", checkTx: true, reCheckTx: true, timeoutHeight: height, expectErr: true},
		{name: "simulate: timeout at current height", checkTx: true, simulate: true, timeoutHeight: height},
		{name: "deliver: timeout at current height", timeoutHeight: height},
		{name: "deliver: timeout before current height", timeoutHeight: height - 1, expectErr: true},
	}

	for _, tc := range testCases {
		suite.Run(tc.name, func() {
			ctx := suite.ctx.WithBlockHeight(height).WithIsCheckTx(tc.checkTx).WithIsReCheckTx(tc.reCheckTx)
			tx := &mockTimeoutTx{timeoutHeight: tc.timeoutHeight}

			_, err := decorator.AnteHandle(ctx, tx, tc.simulate, next)

			if tc.expectErr {
				suite.Require().ErrorIs(err, sdkerrors.ErrTxTimeoutHeight)
			} else {
				suite.Require().NoError(err)
			}
		})
	}
}

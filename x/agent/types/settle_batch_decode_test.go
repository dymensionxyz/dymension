package types_test

import (
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/client"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"
	gogoproto "github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	appparams "github.com/dymensionxyz/dymension/v3/app/params"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func settleBatch(n int) *types.MsgSettleAttestedTransferBatch {
	msg := &types.MsgSettleAttestedTransferBatch{Submitter: "dym1submitter", AgentId: "a1"}
	for i := 0; i < n; i++ {
		msg.Vouchers = append(msg.Vouchers, types.AttestedTransferVoucher{Recipient: "dym1r", Amount: math.NewInt(1), Token: "t"})
	}
	return msg
}

func encoding() (client.TxConfig, codectypes.InterfaceRegistry) {
	enc := appparams.MakeEncodingConfig()
	types.RegisterInterfaces(enc.InterfaceRegistry)
	authz.RegisterInterfaces(enc.InterfaceRegistry)
	return enc.TxConfig, enc.InterfaceRegistry
}

func encodeTx(t *testing.T, msgs ...sdk.Msg) []byte {
	t.Helper()
	txConfig, _ := encoding()
	b := txConfig.NewTxBuilder()
	require.NoError(t, b.SetMsgs(msgs...))
	bz, err := txConfig.TxEncoder()(b.GetTx())
	require.NoError(t, err)
	return bz
}

// spyTxConfig records how many vouchers its decoder materialized, so a tx the
// bounded config rejects can be shown to have decoded none.
type spyTxConfig struct {
	client.TxConfig
	materialized *int
}

func (c spyTxConfig) TxDecoder() sdk.TxDecoder {
	next := c.TxConfig.TxDecoder()
	return func(bz []byte) (sdk.Tx, error) {
		tx, err := next(bz)
		if err != nil {
			return nil, err
		}
		for _, m := range tx.GetMsgs() {
			if b, ok := m.(*types.MsgSettleAttestedTransferBatch); ok {
				*c.materialized += len(b.Vouchers)
			}
		}
		return tx, nil
	}
}

func spyDecoder(materialized *int) sdk.TxDecoder {
	txConfig, registry := encoding()
	return types.NewSettleBatchBoundedTxConfig(spyTxConfig{TxConfig: txConfig, materialized: materialized}, registry).TxDecoder()
}

func TestSettleBatchBoundedTxDecoder(t *testing.T) {
	require.Equal(t, string(types.SettleBatchMsgName), gogoproto.MessageName(&types.MsgSettleAttestedTransferBatch{}))

	t.Run("ceiling decodes", func(t *testing.T) {
		materialized := 0
		tx, err := spyDecoder(&materialized)(encodeTx(t, settleBatch(types.MaxSettleBatchVouchers)))
		require.NoError(t, err)
		batch, ok := tx.GetMsgs()[0].(*types.MsgSettleAttestedTransferBatch)
		require.True(t, ok)
		require.Len(t, batch.Vouchers, types.MaxSettleBatchVouchers)
		require.Equal(t, types.MaxSettleBatchVouchers, materialized)
	})

	t.Run("one over ceiling rejected before decoding", func(t *testing.T) {
		materialized := 0
		tx, err := spyDecoder(&materialized)(encodeTx(t, settleBatch(types.MaxSettleBatchVouchers+1)))
		require.ErrorIs(t, err, sdkerrors.ErrTxDecode)
		require.ErrorContains(t, err, "settle batch vouchers exceed 1024")
		require.Nil(t, tx)
		require.Zero(t, materialized)
	})

	t.Run("ceiling applies per batch message", func(t *testing.T) {
		materialized := 0
		half := types.MaxSettleBatchVouchers/2 + 1
		_, err := spyDecoder(&materialized)(encodeTx(t, settleBatch(half), settleBatch(half)))
		require.NoError(t, err)
		require.Equal(t, 2*half, materialized)
	})

	t.Run("nested in authz exec rejected", func(t *testing.T) {
		exec := authz.NewMsgExec(sdk.AccAddress("grantee"), []sdk.Msg{settleBatch(types.MaxSettleBatchVouchers + 1)})
		materialized := 0
		_, err := spyDecoder(&materialized)(encodeTx(t, &exec))
		require.ErrorContains(t, err, "settle batch vouchers exceed 1024")
		require.Zero(t, materialized)

		ok := authz.NewMsgExec(sdk.AccAddress("grantee"), []sdk.Msg{settleBatch(types.MaxSettleBatchVouchers)})
		_, err = spyDecoder(&materialized)(encodeTx(t, &ok))
		require.NoError(t, err)
	})

	t.Run("other messages unaffected", func(t *testing.T) {
		send := &types.MsgSubmitAttestedTransfer{Submitter: "dym1s", AgentId: "a1", Recipient: "dym1r", Amount: math.NewInt(1), Token: "t"}
		_, err := spyDecoder(new(int))(encodeTx(t, send))
		require.NoError(t, err)
	})
}

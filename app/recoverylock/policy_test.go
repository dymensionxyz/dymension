package recoverylock

import (
	"bytes"
	"context"
	"testing"
	"time"

	"cosmossdk.io/x/feegrant"
	warptypes "github.com/bcp-innovations/hyperlane-cosmos/x/warp/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	transfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	gammtypes "github.com/osmosis-labs/osmosis/v15/x/gamm/types"
	"github.com/stretchr/testify/require"

	delayedacktypes "github.com/dymensionxyz/dymension/v3/x/delayedack/types"
	dymnstypes "github.com/dymensionxyz/dymension/v3/x/dymns/types"
	eibctypes "github.com/dymensionxyz/dymension/v3/x/eibc/types"
	incentivestypes "github.com/dymensionxyz/dymension/v3/x/incentives/types"
	irotypes "github.com/dymensionxyz/dymension/v3/x/iro/types"
	kastypes "github.com/dymensionxyz/dymension/v3/x/kas/types"
	lockuptypes "github.com/dymensionxyz/dymension/v3/x/lockup/types"
	otctypes "github.com/dymensionxyz/dymension/v3/x/otcbuyback/types"
	rollapptypes "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
	sequencertypes "github.com/dymensionxyz/dymension/v3/x/sequencer/types"
	sponsorshiptypes "github.com/dymensionxyz/dymension/v3/x/sponsorship/types"
	streamertypes "github.com/dymensionxyz/dymension/v3/x/streamer/types"
)

type testWithdraw struct{ destination sdk.AccAddress }

func (w testWithdraw) GetDelegatorWithdrawAddr(context.Context, sdk.AccAddress) (sdk.AccAddress, error) {
	return w.destination, nil
}

func TestRecoveryLockDirectRules(t *testing.T) {
	owner := bytes.Repeat([]byte{1}, 20)
	recovery := bytes.Repeat([]byte{2}, 20)
	other := bytes.Repeat([]byte{3}, 20)
	recoveryText, err := bech32.ConvertAndEncode(addressPrefix, recovery)
	require.NoError(t, err)
	otherText, err := bech32.ConvertAndEncode(addressPrefix, other)
	require.NoError(t, err)
	lock := New(&Config{recovery: string(recovery)}, nil, testWithdraw{destination: recovery})
	ctx := sdk.Context{}
	allowed := []sdk.Msg{
		&banktypes.MsgSend{ToAddress: recoveryText},
		&distrtypes.MsgSetWithdrawAddress{WithdrawAddress: recoveryText},
		&distrtypes.MsgWithdrawDelegatorReward{},
		&distrtypes.MsgWithdrawValidatorCommission{},
		&stakingtypes.MsgUndelegate{},
		&authz.MsgRevoke{},
		&lockuptypes.MsgBeginUnlocking{},
		&sponsorshiptypes.MsgClaimRewards{},
	}
	for _, msg := range allowed {
		t.Run(sdk.MsgTypeURL(msg), func(t *testing.T) {
			require.NoError(t, lock.checkRule(ctx, msg, owner))
		})
	}
	refused := []sdk.Msg{
		&banktypes.MsgSend{ToAddress: otherText},
		&banktypes.MsgMultiSend{},
		&vestingtypes.MsgCreateVestingAccount{},
		&stakingtypes.MsgBeginRedelegate{},
		&distrtypes.MsgSetWithdrawAddress{WithdrawAddress: otherText},
		&authz.MsgGrant{},
		&authz.MsgExec{},
		&feegrant.MsgGrantAllowance{},
		&govtypes.MsgDeposit{},
		&transfertypes.MsgTransfer{},
		&rollapptypes.MsgTransferOwnership{},
		&sequencertypes.MsgUpdateRewardAddress{},
		&irotypes.MsgSell{},
		&eibctypes.MsgFulfillOrderAuthorized{},
		&delayedacktypes.MsgFinalizePacket{},
		&lockuptypes.MsgLockTokens{},
		&incentivestypes.MsgAddToGauge{},
		&gammtypes.MsgSwapExactAmountIn{},
		&streamertypes.MsgCreateStream{},
		&sponsorshiptypes.MsgVote{},
		&dymnstypes.MsgAcceptBuyOrder{},
		&otctypes.MsgBuy{},
		&warptypes.MsgRemoteTransfer{},
		&kastypes.MsgBootstrap{},
	}
	for _, msg := range refused {
		t.Run(sdk.MsgTypeURL(msg), func(t *testing.T) {
			require.Error(t, lock.checkRule(ctx, msg, owner))
		})
	}

	lock.distr = testWithdraw{destination: other}
	require.Error(t, lock.checkRule(ctx, &stakingtypes.MsgUndelegate{}, owner))
	require.Error(t, lock.checkRule(ctx, &distrtypes.MsgWithdrawDelegatorReward{}, owner))
}

func TestRecoveryLockBankDebits(t *testing.T) {
	owner := sdk.AccAddress(bytes.Repeat([]byte{1}, 20))
	recovery := sdk.AccAddress(bytes.Repeat([]byte{2}, 20))
	other := sdk.AccAddress(bytes.Repeat([]byte{3}, 20))
	lock := New(&Config{
		height: 5, expiry: 100, recovery: string(recovery),
		listed: map[string]struct{}{string(owner): {}},
	}, nil, nil)
	ctx := sdk.Context{}.WithContext(context.Background()).WithChainID(ChainID).
		WithBlockHeight(5).WithBlockTime(time.Unix(99, 0))

	amount := sdk.NewCoins(sdk.NewInt64Coin("adym", 5))
	bank := Bank{Lock: lock, ModuleAddress: func(string) sdk.AccAddress { return other }}
	require.Error(t, bank.SendCoins(ctx, owner, other, amount))
	require.Error(t, bank.SendCoinsFromAccountToModule(ctx, owner, "test", amount))
	require.Error(t, bank.DelegateCoins(ctx, owner, other, amount))
	require.Error(t, bank.DelegateCoinsFromAccountToModule(ctx, owner, "test", amount))

	_, err := lock.RestrictSend(ctx, owner, recovery, amount)
	require.Error(t, err)
	sponsored := ctx.WithValue(bankSendKey{}, string(owner))
	_, err = lock.RestrictSend(sponsored, owner, recovery, amount)
	require.NoError(t, err)
	_, err = lock.RestrictSend(sponsored, owner, other, amount)
	require.Error(t, err)
	_, err = lock.RestrictSend(ctx, other, owner, amount)
	require.NoError(t, err)
	_, err = lock.RestrictSend(ctx.WithBlockTime(time.Unix(100, 0)), owner, other, amount)
	require.NoError(t, err)

	payment := ctx.WithValue(bridgingFeeKey{}, receiveFee{from: string(owner), to: string(other), coin: amount[0]})
	_, err = lock.RestrictSend(payment, owner, other, amount)
	require.NoError(t, err)
	_, err = lock.RestrictSend(payment, owner, other, sdk.NewCoins(sdk.NewInt64Coin("adym", 6)))
	require.Error(t, err)
}

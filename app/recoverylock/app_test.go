//go:build recoverylock_test

package recoverylock_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	cometproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	evmtypes "github.com/evmos/ethermint/x/evm/types"
	txfeestypes "github.com/osmosis-labs/osmosis/v15/x/txfees/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	appparams "github.com/dymensionxyz/dymension/v3/app/params"
	"github.com/dymensionxyz/dymension/v3/app/recoverylock"
)

type testAppOptions struct{ home string }

func (o testAppOptions) Get(key string) any {
	if key == "home" {
		return o.home
	}
	return nil
}

func TestRecoveryLockSignedTransactions(t *testing.T) {
	listed, payer, second, recovery, other := secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	eth, err := ethcrypto.GenerateKey()
	require.NoError(t, err)
	ethAddress := sdk.AccAddress(ethcrypto.PubkeyToAddress(eth.PublicKey).Bytes())

	addr := func(key cryptotypes.PrivKey) sdk.AccAddress { return sdk.AccAddress(key.PubKey().Address()) }
	start := time.Unix(1_800_000_000, 0)
	expiry := start.Add(4 * time.Second)
	list := []byte(strings.Join([]string{addr(listed).String(), ethAddress.String(), ""}, "\n"))
	manifest := fmt.Appendf(nil, `{"activation_height":2,"expiry_time":%d,"recovery_address":%q,"fee_payers":[%q,%q],"list_count":2,"list_sha256":"%x","test_values":true}`,
		expiry.Unix(), addr(recovery).String(), addr(payer).String(), addr(second).String(), sha256.Sum256(list))
	recoverylock.SetTestConfig(t, manifest, list)

	a := app.New(log.NewNopLogger(), dbm.NewMemDB(), nil, true, testAppOptions{t.TempDir()}, baseapp.SetChainID(recoverylock.ChainID))
	cdc := a.AppCodec()
	genesis := a.DefaultGenesis()
	var evm evmtypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[evmtypes.ModuleName], &evm)
	evm.Params.EnableCreate = false
	evm.Params.EvmDenom = appparams.BaseDenom
	genesis[evmtypes.ModuleName] = cdc.MustMarshalJSON(&evm)
	accounts := []authtypes.GenesisAccount{
		authtypes.NewBaseAccount(addr(listed), listed.PubKey(), 0, 0),
		authtypes.NewBaseAccount(addr(payer), payer.PubKey(), 1, 0),
		authtypes.NewBaseAccount(addr(other), other.PubKey(), 2, 0),
		authtypes.NewBaseAccount(ethAddress, nil, 3, 0),
	}
	grantType := sdk.MsgTypeURL(&banktypes.MsgSend{})
	authorization, err := codectypes.NewAnyWithValue(authz.NewGenericAuthorization(grantType))
	require.NoError(t, err)
	genesis[authz.ModuleName] = cdc.MustMarshalJSON(authz.NewGenesisState([]authz.GrantAuthorization{{
		Granter: addr(listed).String(), Grantee: addr(other).String(), Authorization: authorization,
	}}))

	genesis[authtypes.ModuleName] = cdc.MustMarshalJSON(authtypes.NewGenesisState(authtypes.DefaultParams(), accounts))
	validatorKey := ed25519.GenPrivKey().PubKey()
	valAddr := sdk.ValAddress(addr(other)).String()
	val, err := stakingtypes.NewValidator(valAddr, validatorKey, stakingtypes.Description{Moniker: "local"})
	require.NoError(t, err)
	val.Status = stakingtypes.Bonded
	val.Tokens = sdk.DefaultPowerReduction
	val.DelegatorShares = math.LegacyOneDec()
	delegation := stakingtypes.NewDelegation(addr(other).String(), valAddr, math.LegacyOneDec())
	staking := stakingtypes.DefaultParams()
	staking.BondDenom = appparams.BaseDenom
	genesis[stakingtypes.ModuleName] = cdc.MustMarshalJSON(stakingtypes.NewGenesisState(staking, []stakingtypes.Validator{val}, []stakingtypes.Delegation{delegation}))

	bond := sdk.NewCoin(appparams.BaseDenom, val.Tokens)
	funds := sdk.NewInt64Coin(appparams.BaseDenom, 10_000_000_000_000_000)
	balances := []banktypes.Balance{{Address: authtypes.NewModuleAddress(stakingtypes.BondedPoolName).String(), Coins: sdk.NewCoins(bond)}}
	supply := sdk.NewCoins(bond)
	for _, account := range accounts {
		balances = append(balances, banktypes.Balance{Address: account.GetAddress().String(), Coins: sdk.NewCoins(funds)})
		supply = supply.Add(funds)
	}
	genesis[banktypes.ModuleName] = cdc.MustMarshalJSON(banktypes.NewGenesisState(banktypes.DefaultGenesisState().Params, balances, supply, nil, nil))
	var fees txfeestypes.GenesisState
	cdc.MustUnmarshalJSON(genesis[txfeestypes.ModuleName], &fees)
	fees.Basedenom = appparams.BaseDenom
	genesis[txfeestypes.ModuleName] = cdc.MustMarshalJSON(&fees)
	raw, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = a.InitChain(&abci.RequestInitChain{
		ChainId: recoverylock.ChainID, Time: start, ConsensusParams: apptesting.DefaultConsensusParams, AppStateBytes: raw,
	})
	require.NoError(t, err)

	block := func(height int64, txs ...[]byte) []*abci.ExecTxResult {
		t.Helper()
		result, err := a.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Time: start.Add(time.Duration(height-1) * time.Second), Txs: txs})
		require.NoError(t, err)
		_, err = a.Commit()
		require.NoError(t, err)
		return result.TxResults
	}
	block(1)
	send := banktypes.NewMsgSend(addr(listed), addr(recovery), sdk.NewCoins(sdk.NewInt64Coin(appparams.BaseDenom, 10)))
	toOther := banktypes.NewMsgSend(addr(listed), addr(other), send.Amount)
	unsupported := signCosmos(t, a, nil, toOther, listed)
	sponsored := signCosmos(t, a, addr(payer), send, listed, payer)
	unsignedPayer := signCosmos(t, a, addr(payer), send, listed)
	selfPaid := signCosmos(t, a, nil, send, listed)
	inner := authz.NewMsgExec(addr(other), []sdk.Msg{send})
	outer := authz.NewMsgExec(addr(other), []sdk.Msg{&inner})
	wrapped := signCosmos(t, a, nil, &outer, other)

	ethSigner := ethtypes.NewEIP155Signer(big.NewInt(1100))
	ethTx, err := ethtypes.SignTx(ethtypes.NewTransaction(0, common.BytesToAddress(addr(recovery)), big.NewInt(10), 21000, big.NewInt(1_000_000_000), nil), ethSigner, eth)
	require.NoError(t, err)
	ethMsg := new(evmtypes.MsgEthereumTx)
	require.NoError(t, ethMsg.FromEthereumTx(ethTx))
	ethEnvelope, err := ethMsg.BuildTx(a.TxConfig().NewTxBuilder(), appparams.BaseDenom)
	require.NoError(t, err)
	ethRaw, err := a.TxConfig().TxEncoder()(ethEnvelope)
	require.NoError(t, err)
	// CheckTx at the active height follows the block that establishes it.
	block(2)
	for _, tc := range []struct {
		raw []byte
		log string
	}{
		{unsupported, "destination is outside the recovery policy"},
		{selfPaid, "listed accounts cannot pay transaction fees"},
		{wrapped, "delegated execution involving a listed account is disabled"},
		{unsignedPayer, ""},
		{ethRaw, "native Ethereum transactions cannot carry a recovery fee payer"},
		{sponsored, ""},
	} {
		result, err := a.CheckTx(&abci.RequestCheckTx{Tx: tc.raw})
		require.NoError(t, err)
		if string(tc.raw) == string(sponsored) {
			require.Zero(t, result.Code, result.Log)
		} else {
			require.NotZero(t, result.Code, result.Log)
			require.Contains(t, result.Log, tc.log)
		}
	}
	txResults := block(3, unsupported, selfPaid, unsignedPayer, wrapped, ethRaw, sponsored)
	require.Len(t, txResults, 6)
	for _, result := range txResults[:5] {
		require.NotZero(t, result.Code, result.Log)
	}
	require.Zero(t, txResults[5].Code, txResults[5].Log)
	ctx := a.NewUncachedContext(false, cometproto.Header{Height: 3, Time: start.Add(2 * time.Second)})
	require.Equal(t, "10", a.BankKeeper.GetBalance(ctx, addr(recovery), appparams.BaseDenom).Amount.String())
	require.Equal(t, funds.Amount.SubRaw(10).String(), a.BankKeeper.GetBalance(ctx, addr(listed), appparams.BaseDenom).Amount.String())
	require.Equal(t, funds.Amount.String(), a.BankKeeper.GetBalance(ctx, ethAddress, appparams.BaseDenom).Amount.String())
	grant, _ := a.AuthzKeeper.GetAuthorization(ctx, addr(other), addr(listed), grantType)
	require.NotNil(t, grant)

	revoke := authz.NewMsgRevoke(addr(listed), addr(other), grantType)
	// Use a sponsored envelope to revoke the existing grant within the active window.
	revocation := signCosmosSequence(t, a, addr(payer), &revoke, 1, listed, payer)
	results := block(4, revocation)
	require.Zero(t, results[0].Code, results[0].Log)
	ctx = a.NewUncachedContext(false, cometproto.Header{Height: 4, Time: start.Add(3 * time.Second)})
	grant, _ = a.AuthzKeeper.GetAuthorization(ctx, addr(other), addr(listed), grantType)
	require.Nil(t, grant)
	afterExpiry := signCosmosSequence(t, a, nil, toOther, 2, listed)
	results = block(5, afterExpiry)
	require.Zero(t, results[0].Code, results[0].Log)
}

func signCosmos(t *testing.T, a *app.App, payer sdk.AccAddress, msg sdk.Msg, keys ...cryptotypes.PrivKey) []byte {
	t.Helper()
	return signCosmosSequence(t, a, payer, msg, 0, keys...)
}

func signCosmosSequence(t *testing.T, a *app.App, payer sdk.AccAddress, msg sdk.Msg, sequence uint64, keys ...cryptotypes.PrivKey) []byte {
	t.Helper()
	builder := a.TxConfig().NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msg))
	builder.SetFeePayer(payer)
	builder.SetGasLimit(300_000)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(appparams.BaseDenom, 1_000_000_000_000_000)))
	sigs := make([]signing.SignatureV2, len(keys))
	for i, key := range keys {
		sigs[i] = signing.SignatureV2{
			PubKey: key.PubKey(), Sequence: sequence, Data: &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT},
		}
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	ctx := a.NewUncachedContext(false, cometproto.Header{})
	for i, key := range keys {
		account := a.AccountKeeper.GetAccount(ctx, sdk.AccAddress(key.PubKey().Address()))
		require.NotNil(t, account)
		signature, err := clienttx.SignWithPrivKey(t.Context(), signing.SignMode_SIGN_MODE_DIRECT,
			authsigning.SignerData{ChainID: recoverylock.ChainID, AccountNumber: account.GetAccountNumber()},
			builder, key, a.TxConfig(), sequence)
		require.NoError(t, err)
		sigs[i] = signature
	}
	require.NoError(t, builder.SetSignatures(sigs...))
	b, err := a.TxConfig().TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return b
}

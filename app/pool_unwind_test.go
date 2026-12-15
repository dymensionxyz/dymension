package app_test

import (
	"encoding/binary"
	"testing"
	"time"

	"cosmossdk.io/math"
	cometbftproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/group"
	gammkeeper "github.com/osmosis-labs/osmosis/v15/x/gamm/keeper"
	"github.com/osmosis-labs/osmosis/v15/x/gamm/pool-models/balancer"
	gammtypes "github.com/osmosis-labs/osmosis/v15/x/gamm/types"
	poolmanagertypes "github.com/osmosis-labs/osmosis/v15/x/poolmanager/types"
	txfeestypes "github.com/osmosis-labs/osmosis/v15/x/txfees/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	lockupkeeper "github.com/dymensionxyz/dymension/v3/x/lockup/keeper"
	lockuptypes "github.com/dymensionxyz/dymension/v3/x/lockup/types"
	otcbuybacktypes "github.com/dymensionxyz/dymension/v3/x/otcbuyback/types"
)

const (
	// the pool pairs the fee denom of the chain with a six decimal bridged token, which is the shape of every pool
	// the exploit drained
	unwindBase  = "adym"
	unwindQuote = "usdc"

	// a denom no pool of these tests trades, so what happens to it is what happens to anything donated to a pool
	unwindDonated = "bar"

	unwindLockDuration = 60 * time.Second

	// ids no drained pool uses, so a direct call on them cannot be confused with the real step
	unwindTestPoolID  = uint64(1001)
	unwindOtherPoolID = uint64(1002)
)

var (
	// the books of the test pool: 500 of the fee denom at 18 decimals against 500 of the bridged token at 6
	unwindBookBase  = sdk.NewCoin(unwindBase, unwindShares(500))
	unwindBookQuote = sdk.NewCoin(unwindQuote, math.NewInt(500_000_000))

	// what the account really holds of the bridged token after the drain, far below what the book still claims
	unwindRealQuote = math.NewInt(1001)
)

// unwindShares is n whole pool shares in the base units the gamm module counts them in.
func unwindShares(n int64) math.Int {
	return math.NewIntFromBigInt(gammtypes.OneShare.MulRaw(n).BigInt())
}

func unwindCtx(a *app.App, chainID string) sdk.Context {
	return a.NewContextLegacy(false, cometbftproto.Header{
		Height:  1,
		ChainID: chainID,
		Time:    time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC),
	}).WithChainID(chainID)
}

// unwindHolder builds the n-th holder address.
func unwindHolder(n int) sdk.AccAddress {
	addr := make([]byte, 20)
	binary.BigEndian.PutUint64(addr[12:], uint64(n)) //nolint:gosec // test counter
	return addr
}

// compensationStandIn stands in for the mainnet compensation address, which is not decided yet. The guard only takes
// an account which has a public key on record, so every test which expects funds to move names one of these.
func compensationStandIn(t *testing.T, a *app.App, ctx sdk.Context) sdk.AccAddress {
	t.Helper()
	return accountWithPubKey(t, a, ctx, "compensation")
}

// accountWithPubKey puts an account in state in the shape of one which has signed a transaction: a base account
// carrying the public key of the key that signed.
func accountWithPubKey(t *testing.T, a *app.App, ctx sdk.Context, seed string) sdk.AccAddress {
	t.Helper()

	pub := secp256k1.GenPrivKeyFromSecret([]byte(seed)).PubKey()
	account := a.AccountKeeper.NewAccountWithAddress(ctx, sdk.AccAddress(pub.Address()))
	require.NoError(t, account.SetPubKey(pub))
	a.AccountKeeper.SetAccount(ctx, account)

	return account.GetAddress()
}

// accountWithoutPubKey puts an account in state in the shape of one which has only ever received: the bank opens one
// of these for any address somebody sends to, and nothing about it says anybody holds its key.
func accountWithoutPubKey(t *testing.T, a *app.App, ctx sdk.Context, seed string) sdk.AccAddress {
	t.Helper()

	addr := sdk.AccAddress(secp256k1.GenPrivKeyFromSecret([]byte(seed)).PubKey().Address())
	a.AccountKeeper.SetAccount(ctx, a.AccountKeeper.NewAccountWithAddress(ctx, addr))

	return addr
}

// groupPolicyAccount creates a group and a group policy through the group keeper and returns the policy's account.
// x/group derives a 32 byte address for it and stores a plain base account there which already carries a public key,
// a module credential, so a public key is on record although nobody has ever signed for the address.
func groupPolicyAccount(t *testing.T, a *app.App, ctx sdk.Context) sdk.AccAddress {
	t.Helper()

	msg, err := group.NewMsgCreateGroupWithPolicy(apptesting.Alice,
		[]group.MemberRequest{{Address: apptesting.Alice, Weight: "1"}}, "", "", false,
		group.NewThresholdDecisionPolicy("1", time.Minute, 0))
	require.NoError(t, err)

	created, err := a.GroupKeeper.CreateGroupWithPolicy(ctx, msg)
	require.NoError(t, err)

	return sdk.MustAccAddressFromBech32(created.GroupPolicyAddress)
}

// createUnwindPool creates a balancer pool at exactly poolID and returns its account address. Alice pays for it and
// receives all of the initial shares.
func createUnwindPool(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64, book sdk.Coins) sdk.AccAddress {
	t.Helper()

	params := a.GAMMKeeper.GetParams(ctx)
	// mainnet allows the fee denom; the module default is the staking denom, which no pool here uses
	params.AllowedPoolCreationDenoms = []string{unwindBase}
	a.GAMMKeeper.SetParams(ctx, params)

	alice := sdk.MustAccAddressFromBech32(apptesting.Alice)
	apptesting.FundAccount(a, ctx, alice, book.Add(params.PoolCreationFee...))

	assets := make([]balancer.PoolAsset, 0, len(book))
	for _, coin := range book {
		assets = append(assets, balancer.PoolAsset{Weight: math.NewInt(100), Token: coin})
	}

	a.PoolManagerKeeper.SetNextPoolId(ctx, poolID)
	created, err := a.GAMMKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(alice, balancer.PoolParams{
		SwapFee: math.LegacyNewDecWithPrec(2, 3),
		ExitFee: math.LegacyZeroDec(),
	}, assets, ""))
	require.NoError(t, err)
	require.Equal(t, poolID, created)

	return gammtypes.NewPoolAddress(poolID)
}

// drainUnwindPool takes the bridged side of the pool account down to what the exploit left, without touching the
// pool's book. That gap between book and bank is what freezes every exit.
func drainUnwindPool(t *testing.T, a *app.App, ctx sdk.Context, poolAddr sdk.AccAddress, keep math.Int) {
	t.Helper()

	held := a.BankKeeper.GetBalance(ctx, poolAddr, unwindQuote)
	taken := sdk.NewCoins(sdk.NewCoin(unwindQuote, held.Amount.Sub(keep)))
	require.NoError(t, a.BankKeeper.SendCoins(ctx, poolAddr, unwindHolder(999), taken))
	require.Equal(t, keep, a.BankKeeper.GetBalance(ctx, poolAddr, unwindQuote).Amount)
}

// emptyUnwindPool takes both traded sides of the pool account to zero, which is the state of a pool whose balances
// somebody else has already moved on by the time the activation runs.
func emptyUnwindPool(t *testing.T, a *app.App, ctx sdk.Context, poolAddr sdk.AccAddress) {
	t.Helper()

	require.NoError(t, a.BankKeeper.SendCoins(ctx, poolAddr, unwindHolder(999), assetBalances(a, ctx, poolAddr)))
	require.True(t, assetBalances(a, ctx, poolAddr).IsZero())
}

// unwindShareOut is one holder's share of a pool, in whole shares.
type unwindShareOut struct {
	holder sdk.AccAddress
	// free is paid straight to the holder, each entry of locked becomes one lock, and unlocking begins them
	free      int64
	locked    []int64
	unlocking bool
}

func (o unwindShareOut) shares() math.Int {
	total := o.free
	for _, amt := range o.locked {
		total += amt
	}
	return unwindShares(total)
}

// spreadUnwindShares moves shares from Alice out to the holders and locks the ones which are meant to be locked.
func spreadUnwindShares(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64, outs []unwindShareOut) {
	t.Helper()

	shareDenom := gammtypes.GetPoolShareDenom(poolID)
	alice := sdk.MustAccAddressFromBech32(apptesting.Alice)

	for _, out := range outs {
		require.NoError(t, a.BankKeeper.SendCoins(ctx, alice, out.holder,
			sdk.NewCoins(sdk.NewCoin(shareDenom, out.shares()))))

		for _, amt := range out.locked {
			lock, err := a.LockupKeeper.CreateLock(ctx, out.holder,
				sdk.NewCoins(sdk.NewCoin(shareDenom, unwindShares(amt))), unwindLockDuration)
			require.NoError(t, err)
			if out.unlocking {
				_, err := a.LockupKeeper.BeginUnlock(ctx, lock.ID, nil)
				require.NoError(t, err)
			}
		}
	}
}

// assetBalances is what an account holds of the pool's two traded denoms.
func assetBalances(a *app.App, ctx sdk.Context, addr sdk.AccAddress) sdk.Coins {
	return sdk.NewCoins(
		a.BankKeeper.GetBalance(ctx, addr, unwindBase),
		a.BankKeeper.GetBalance(ctx, addr, unwindQuote),
	)
}

// holderBalances is every balance of every holder, which after an unwind has to be what it was before it.
func holderBalances(a *app.App, ctx sdk.Context, outs []unwindShareOut) map[string]string {
	out := map[string]string{}
	for _, o := range outs {
		out[o.holder.String()] = a.BankKeeper.GetAllBalances(ctx, o.holder).String()
	}
	return out
}

// totalSupply is what the bank reports of every denom there is. The unwind neither mints nor burns, so it may not
// move by a single unit.
func totalSupply(a *app.App, ctx sdk.Context) sdk.Coins {
	total := sdk.NewCoins()
	a.BankKeeper.IterateTotalSupply(ctx, func(coin sdk.Coin) bool {
		total = total.Add(coin)
		return false
	})
	return total
}

func shareLocks(a *app.App, ctx sdk.Context, poolID uint64) []lockuptypes.PeriodLock {
	return a.LockupKeeper.GetLocksLongerThanDurationDenom(ctx, gammtypes.GetPoolShareDenom(poolID), 0)
}

func feeTokenDenoms(a *app.App, ctx sdk.Context) []string {
	var denoms []string
	for _, feeToken := range a.TxFeesKeeper.GetFeeTokens(ctx) {
		denoms = append(denoms, feeToken.Denom)
	}
	return denoms
}

// unwindTestPool sets up the drained pool the tests below work on: holders which are free, bonded locked, unlocking,
// and one owner with two locks, plus Alice holding the rest.
func unwindTestPool(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64) (sdk.AccAddress, []unwindShareOut) {
	t.Helper()

	poolAddr := createUnwindPool(t, a, ctx, poolID, sdk.NewCoins(unwindBookBase, unwindBookQuote))
	outs := []unwindShareOut{
		{holder: unwindHolder(1), free: 10},
		{holder: unwindHolder(2), free: 7},
		{holder: unwindHolder(3), locked: []int64{20}},
		{holder: unwindHolder(4), locked: []int64{13}, unlocking: true},
		{holder: unwindHolder(5), locked: []int64{9, 11}},
	}
	spreadUnwindShares(t, a, ctx, poolID, outs)
	drainUnwindPool(t, a, ctx, poolAddr, unwindRealQuote)

	// Alice keeps what was not handed out, so she is a holder too
	outs = append(outs, unwindShareOut{
		holder: sdk.MustAccAddressFromBech32(apptesting.Alice),
		free:   30,
	})
	return poolAddr, outs
}

// requirePoolUnusable checks that the three ways into a pool all refuse an unwound one.
func requirePoolUnusable(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64) {
	t.Helper()

	server := gammkeeper.NewMsgServerImpl(a.GAMMKeeper)

	_, err := server.SwapExactAmountIn(ctx, &gammtypes.MsgSwapExactAmountIn{
		Sender:            apptesting.Alice,
		Routes:            []poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: unwindQuote}},
		TokenIn:           sdk.NewCoin(unwindBase, math.NewInt(1000)),
		TokenOutMinAmount: math.ZeroInt(),
	})
	require.Error(t, err, "swap")

	_, err = server.JoinPool(ctx, &gammtypes.MsgJoinPool{
		Sender:         apptesting.Alice,
		PoolId:         poolID,
		ShareOutAmount: unwindShares(1),
		TokenInMaxs:    sdk.NewCoins(),
	})
	require.Error(t, err, "join")

	_, err = server.ExitPool(ctx, &gammtypes.MsgExitPool{
		Sender:        apptesting.Alice,
		PoolId:        poolID,
		ShareInAmount: unwindShares(1),
		TokenOutMins:  sdk.NewCoins(),
	})
	require.Error(t, err, "exit")
}

// The pool account is short of its bridged side, so what moves is what the account really holds and not what the
// book claims. Nothing is paid to a holder, nothing is minted or burnt and no lock is opened: the shares are the
// record the off chain claim is computed from.
func TestUnwindPoolMovesTheRealBalanceToTheCompensationAddress(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, outs := unwindTestPool(t, a, ctx, unwindTestPoolID)
	require.NoError(t, a.OTCBuybackKeeper.SetAcceptedToken(ctx, unwindQuote, otcbuybacktypes.TokenData{
		PoolId: unwindTestPoolID, LastAveragePrice: math.LegacyOneDec(),
	}))

	// a denom the pool does not trade, which whoever sent it there is still owed
	donated := sdk.NewCoins(sdk.NewCoin(unwindDonated, math.NewInt(777)))
	apptesting.FundAccount(a, ctx, poolAddr, donated)

	realBase := a.BankKeeper.GetBalance(ctx, poolAddr, unwindBase)
	realQuote := a.BankKeeper.GetBalance(ctx, poolAddr, unwindQuote)
	require.True(t, realQuote.Amount.LT(unwindBookQuote.Amount), "the fixture is meant to leave the book above the bank")

	toBefore := a.BankKeeper.GetAllBalances(ctx, to)
	supplyBefore := totalSupply(a, ctx)
	holdersBefore := holderBalances(a, ctx, outs)
	locksBefore := shareLocks(a, ctx, unwindTestPoolID)
	require.Len(t, locksBefore, 4)
	liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)
	require.Contains(t, feeTokenDenoms(a, ctx), unwindQuote)

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	moved := sdk.NewCoins(realBase, realQuote)
	require.Equal(t, moved.String(), a.BankKeeper.GetAllBalances(ctx, to).Sub(toBefore...).String(),
		"the compensation address grows by exactly what the pool account really held of its own denoms")
	require.Equal(t, donated.String(), a.BankKeeper.GetAllBalances(ctx, poolAddr).String(),
		"the traded denoms are gone and the donation stays where it was sent")

	require.Equal(t, supplyBefore.String(), totalSupply(a, ctx).String(),
		"nothing is minted or burnt, the share denom included")
	require.Equal(t, holdersBefore, holderBalances(a, ctx, outs), "no holder is paid and no holder loses a share")
	require.Equal(t, locksBefore, shareLocks(a, ctx, unwindTestPoolID), "every lock on the shares still stands")

	requirePoolGone(t, a, ctx, unwindTestPoolID)
	requirePoolUnusable(t, a, ctx, unwindTestPoolID)

	require.Equal(t, liquidityBefore.Sub(unwindBookBase, unwindBookQuote).String(),
		a.GAMMKeeper.GetTotalLiquidity(ctx).String(),
		"the counter tracks the books, so it comes down by the book amounts")
	require.NotContains(t, feeTokenDenoms(a, ctx), unwindQuote, "the fee route through the pool is gone")

	accepted, err := a.OTCBuybackKeeper.GetAllAcceptedTokens(ctx)
	require.NoError(t, err)
	require.Empty(t, accepted, "the token priced through the pool is no longer accepted")

	msg, broke := lockupkeeper.AllInvariants(*a.LockupKeeper)(ctx)
	require.False(t, broke, msg)
	msg, broke = gammkeeper.AllInvariants(*a.GAMMKeeper, a.BankKeeper)(ctx)
	require.False(t, broke, msg)
}

// A pool whose balances somebody has already moved on has nothing to send, which is not a reason to leave it open.
func TestUnwindPoolWithNothingLeftClosesWithoutASend(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, unwindTestPoolID)
	emptyUnwindPool(t, a, ctx, poolAddr)
	toBefore := a.BankKeeper.GetAllBalances(ctx, to)

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	require.Equal(t, toBefore.String(), a.BankKeeper.GetAllBalances(ctx, to).String())
	requirePoolGone(t, a, ctx, unwindTestPoolID)
}

// The step runs once at the activation height, but a pool which is already gone must not move anything a second time.
func TestUnwindPoolSecondRunIsANoOp(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	unwindTestPool(t, a, ctx, unwindTestPoolID)
	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	moved := a.BankKeeper.GetAllBalances(ctx, to)
	liquidity := a.GAMMKeeper.GetTotalLiquidity(ctx)

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	require.Equal(t, moved.String(), a.BankKeeper.GetAllBalances(ctx, to).String())
	require.Equal(t, liquidity.String(), a.GAMMKeeper.GetTotalLiquidity(ctx).String())
}

// Only the named pool is touched: another pool keeps its account, its shares and its fee route, and a lock on an
// unrelated denom keeps standing.
func TestUnwindPoolLeavesOtherPoolsAndLocksAlone(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	otherBook := sdk.NewCoins(unwindBookBase, sdk.NewCoin(unwindDonated, unwindShares(100)))
	otherAddr := createUnwindPool(t, a, ctx, unwindOtherPoolID, otherBook)
	otherDenom := gammtypes.GetPoolShareDenom(unwindOtherPoolID)
	spreadUnwindShares(t, a, ctx, unwindOtherPoolID, []unwindShareOut{
		{holder: unwindHolder(11), locked: []int64{40}},
	})

	unwindTestPool(t, a, ctx, unwindTestPoolID)

	otherBalances := a.BankKeeper.GetAllBalances(ctx, otherAddr)
	otherSupply := a.BankKeeper.GetSupply(ctx, otherDenom)
	otherLocks := shareLocks(a, ctx, unwindOtherPoolID)
	require.Len(t, otherLocks, 1)

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	require.Equal(t, otherBalances, a.BankKeeper.GetAllBalances(ctx, otherAddr))
	require.Equal(t, otherSupply, a.BankKeeper.GetSupply(ctx, otherDenom))
	require.Equal(t, otherLocks, shareLocks(a, ctx, unwindOtherPoolID))
	_, err := a.GAMMKeeper.GetPoolAndPoke(ctx, unwindOtherPoolID)
	require.NoError(t, err)
	require.Contains(t, feeTokenDenoms(a, ctx), unwindDonated)
}

// The OTC buyback module prices its accepted tokens through a pool and updates them every block. A token priced
// through an unwound pool is dropped; the others stay registered.
func TestUnwindPoolDropsOnlyItsOwnAcceptedToken(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	unwindTestPool(t, a, ctx, unwindTestPoolID)
	require.NoError(t, a.OTCBuybackKeeper.SetAcceptedToken(ctx, unwindQuote, otcbuybacktypes.TokenData{
		PoolId: unwindTestPoolID, LastAveragePrice: math.LegacyOneDec(),
	}))
	require.NoError(t, a.OTCBuybackKeeper.SetAcceptedToken(ctx, unwindDonated, otcbuybacktypes.TokenData{
		PoolId: unwindOtherPoolID, LastAveragePrice: math.LegacyOneDec(),
	}))

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	accepted, err := a.OTCBuybackKeeper.GetAllAcceptedTokens(ctx)
	require.NoError(t, err)
	require.Len(t, accepted, 1)
	require.Equal(t, unwindDonated, accepted[0].Denom)
}

// The pair is only taken for as long as a pool record holds it, so the replacement pool, and the fee route which
// comes with it, can be created in the same block.
func TestUnwindPoolFreesThePairForAReplacement(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	unwindTestPool(t, a, ctx, unwindTestPoolID)
	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))
	require.NotContains(t, feeTokenDenoms(a, ctx), unwindQuote)

	alice := sdk.MustAccAddressFromBech32(apptesting.Alice)
	book := sdk.NewCoins(unwindBookBase, unwindBookQuote)
	apptesting.FundAccount(a, ctx, alice, book.Add(a.GAMMKeeper.GetParams(ctx).PoolCreationFee...))

	msg := balancer.NewMsgCreateBalancerPool(alice, balancer.PoolParams{
		SwapFee: math.LegacyNewDecWithPrec(2, 3),
		ExitFee: math.LegacyZeroDec(),
	}, []balancer.PoolAsset{
		{Weight: math.NewInt(100), Token: unwindBookBase},
		{Weight: math.NewInt(100), Token: unwindBookQuote},
	}, "")
	res, err := gammkeeper.NewBalancerMsgServerImpl(a.GAMMKeeper).CreateBalancerPool(ctx, &msg)
	require.NoError(t, err)
	require.NotEqual(t, unwindTestPoolID, res.PoolID, "pool ids are never reused")
	require.Contains(t, feeTokenDenoms(a, ctx), unwindQuote, "the new pool re-registers the fee route")
}

// Somebody sent the pool account more of a denom its book names than the book claims. The book only says which
// denoms are the pool's own: what moves is the whole real balance, the donation with it.
func TestUnwindPoolMovesABalanceAboveTheBook(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, unwindTestPoolID)
	apptesting.FundAccount(a, ctx, poolAddr, sdk.NewCoins(sdk.NewCoin(unwindBase, unwindShares(25))))

	held := assetBalances(a, ctx, poolAddr)
	require.True(t, held.AmountOf(unwindBase).GT(unwindBookBase.Amount),
		"the fixture is meant to leave the bank above the book")
	liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	require.Equal(t, held.String(), assetBalances(a, ctx, to).String(), "the donation moves with the rest")
	require.True(t, assetBalances(a, ctx, poolAddr).IsZero())
	require.Equal(t, liquidityBefore.Sub(unwindBookBase, unwindBookQuote).String(),
		a.GAMMKeeper.GetTotalLiquidity(ctx).String(),
		"the counter tracks the books, so it still comes down by the book and not by what was really there")
}

// A fee token is valued by walking its route pool by pool, so a registration whose route touches the unwound pool
// anywhere along it has to go. One which never touches it stays, however many hops it has.
func TestUnwindPoolDeletesEveryFeeTokenRoutedThroughIt(t *testing.T) {
	const (
		feeFirst     = "feefirst"
		feeMiddle    = "feemiddle"
		feeLast      = "feelast"
		feeUntouched = "feeuntouched"
	)

	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	unwindTestPool(t, a, ctx, unwindTestPoolID)
	createUnwindPool(t, a, ctx, unwindOtherPoolID, sdk.NewCoins(unwindBookBase, sdk.NewCoin(unwindDonated, unwindShares(100))))

	hop := func(poolID uint64, out string) poolmanagertypes.SwapAmountInRoute {
		return poolmanagertypes.SwapAmountInRoute{PoolId: poolID, TokenOutDenom: out}
	}
	through := hop(unwindTestPoolID, unwindBase)
	past := hop(unwindOtherPoolID, unwindDonated)

	for denom, route := range map[string][]poolmanagertypes.SwapAmountInRoute{
		feeFirst:     {through, past},
		feeMiddle:    {past, through, past},
		feeLast:      {past, through},
		feeUntouched: {past, past},
	} {
		require.NoError(t, a.TxFeesKeeper.SetFeeToken(ctx, txfeestypes.FeeToken{Denom: denom, Route: route}))
	}

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))

	denoms := feeTokenDenoms(a, ctx)
	require.NotContains(t, denoms, feeFirst)
	require.NotContains(t, denoms, feeMiddle)
	require.NotContains(t, denoms, feeLast)
	require.Contains(t, denoms, feeUntouched)
}

// An unwound pool leaves a share denom with holders, locks and a gauge and no pool behind it. Nothing downstream may
// stumble over that, and the holders must still be able to work their locks.
func TestBlocksRunCleanAfterAnUnwind(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	_, outs := unwindTestPool(t, a, ctx, unwindTestPoolID)
	shareDenom := gammtypes.GetPoolShareDenom(unwindTestPoolID)
	require.NoError(t, a.OTCBuybackKeeper.SetAcceptedToken(ctx, unwindQuote, otcbuybacktypes.TokenData{
		PoolId: unwindTestPoolID, LastAveragePrice: math.LegacyOneDec(),
	}))

	require.NoError(t, app.UnwindPool(&a.AppKeepers, ctx, unwindTestPoolID, to))
	require.True(t, a.BankKeeper.GetSupply(ctx, shareDenom).IsPositive(), "the shares outlive the pool")
	gauges, err := a.IncentivesKeeper.GetGaugesForDenom(ctx, shareDenom)
	require.NoError(t, err)
	require.NotEmpty(t, gauges, "so does the gauge which pays their lockers")
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx), "and there is no stream to fund that gauge")

	// a holder of the dead shares begins the unlock, which the lockup end blocker finishes once the block time is
	// past the lock duration
	locked := outs[2]
	locks := shareLocks(a, ctx, unwindTestPoolID)
	require.Len(t, locks, 4)
	require.Equal(t, locked.holder.String(), locks[0].Owner)
	_, err = a.LockupKeeper.BeginUnlock(ctx, locks[0].ID, nil)
	require.NoError(t, err)

	// 25 hours a block, so every one of them ends a day epoch and every lock has long since matured. The lockup end
	// blocker only withdraws from height 6 on, so the unlock needs the blocks past that.
	runBlocks(t, a, ctx, 2, 8, 25*time.Hour)

	require.Equal(t, locked.shares(), a.BankKeeper.GetBalance(ctx, locked.holder, shareDenom).Amount,
		"the unlocked shares are back with their owner")
	_, err = a.LockupKeeper.CreateLock(ctx, locked.holder,
		sdk.NewCoins(sdk.NewCoin(shareDenom, locked.shares())), unwindLockDuration)
	require.NoError(t, err)

	runBlocks(t, a, ctx, 9, 11, 25*time.Hour)

	msg, broke := lockupkeeper.AllInvariants(*a.LockupKeeper)(ctx)
	require.False(t, broke, msg)
	msg, broke = gammkeeper.AllInvariants(*a.GAMMKeeper, a.BankKeeper)(ctx)
	require.False(t, broke, msg)
}

// runBlocks drives whole blocks from height first to last, each one step further ahead in block time.
func runBlocks(t *testing.T, a *app.App, ctx sdk.Context, first, last int64, step time.Duration) {
	t.Helper()

	for h := first; h <= last; h++ {
		blockCtx := ctx.WithBlockHeight(h).WithBlockTime(ctx.BlockTime().Add(time.Duration(h) * step))
		require.NotPanics(t, func() {
			_, err := a.BeginBlocker(blockCtx)
			require.NoError(t, err)
			_, err = a.EndBlocker(blockCtx)
			require.NoError(t, err)
		}, "height %d", h)
	}
}

// The ids and the chain id are what decides whose funds move, and a wrong one is not something a test of the
// mechanics would catch. They are pinned here against the mainnet state the unwind was written for.
func TestUnwindTargetsArePinned(t *testing.T) {
	require.Equal(t, "dymension_1100-1", app.MainnetChainID)
	require.Equal(t, []uint64{70, 2, 5, 65, 28, 9}, app.DrainedPoolIDs)
	require.Equal(t, uint64(10), app.PoolStreamID)
}

// mainnetPoolAccounts are the accounts the six drained pools really hold their balances in, read off mainnet. Three
// of them are 32 bytes long, from the address form gamm used when they were created, so deriving them from the pool
// id gives a different address and a check against a derived one would not see them.
var mainnetPoolAccounts = map[uint64]string{
	70: "dym1d9rzl30rdgm2rlq4vp39wzjstt9suluagleagp",
	2:  "dym1500hy75krs9e8t50aav6fahk8sxhajn9ctp40qwvvn8tcprkk6wsej4zfy",
	5:  "dym1j5l9ysw5xv0uqz9uh7mcg0l5rlerqm695ec9kkg2t8rp600zv47quylh6d",
	65: "dym14althqshzmfuxhsygxv0dg58954w096a2gsrux",
	28: "dym1k8gjvcjcz0dt2pdu5q9xfswxtppwlrdx0t3yzv",
	9:  "dym19fm8jtzyw8ujsnsqm5rznudn8fhhkykjh4ra8rvx9lsfslw2pc2s6luq9n",
}

// EXPECTED TO FAIL until the compensation address is decided. It is the guard which stops a release being cut with
// an empty one: without it the step would move nothing and every pool would stay frozen.
//
// Only what is decided off chain can be checked here. Whether the account exists, is not a module account and has a
// public key on record are facts about mainnet state, which no test app holds; the guard checks those at the
// activation height and refuses the whole step if any of them does not hold.
func TestCompensationAddressIsSet(t *testing.T) {
	to, err := sdk.AccAddressFromBech32(app.CompensationAddress)
	require.NoError(t, err, "the address the drained pools are moved to is not set")
	require.Len(t, to.Bytes(), 20, "only a 20 byte account address can receive the pools")
	require.False(t, to.Equals(sdk.AccAddress(make([]byte, 20))), "the zero address cannot receive the pools")

	for _, id := range app.DrainedPoolIDs {
		account, ok := mainnetPoolAccounts[id]
		require.True(t, ok, "pool %d has no mainnet account on record here", id)
		require.NotEqual(t, account, to.String(), "the address is the account of pool %d", id)
	}
	for module := range app.ModuleAccountAddrs() {
		require.NotEqual(t, module, to.String(), "the address is a module account of this app")
	}
}

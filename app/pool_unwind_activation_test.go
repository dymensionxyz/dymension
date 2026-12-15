package app_test

import (
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/osmosis-labs/osmosis/v15/x/gamm/pool-models/balancer"
	gammtypes "github.com/osmosis-labs/osmosis/v15/x/gamm/types"
	txfeestypes "github.com/osmosis-labs/osmosis/v15/x/txfees/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	incentivestypes "github.com/dymensionxyz/dymension/v3/x/incentives/types"
	otcbuybacktypes "github.com/dymensionxyz/dymension/v3/x/otcbuyback/types"
	streamertypes "github.com/dymensionxyz/dymension/v3/x/streamer/types"
)

// The step reads its pool ids from a fixed list, so the test pools are created with those very ids: the pool
// manager's id counter is the only thing which decides them, and it is writable. That keeps the whole chain of
// sentinel, gate, chain id and id list under test, with nothing about the step itself stubbed out.
var (
	gatedPoolID      = app.DrainedPoolIDs[0] // the one the stream is tied to
	gatedOtherPoolID = app.DrainedPoolIDs[1]
)

// What the step logs for a pool it closed, for a pool it could not close, for a stream it could not stop and for a
// compensation address it refused. The gate logs "Activation step discarded." instead when a whole step is thrown
// away, which is the thing these tests have to tell apart.
const (
	unwoundPoolLog         = "Unwound a drained pool."
	poolDiscardedLog       = "Pool unwind discarded."
	streamStopDiscardedLog = "Stream stop discarded."
	compensationRefusedLog = "Pool unwind skipped, the compensation address cannot receive the pools."
)

// unwindGate is the real gate, over the real disable list, running the real step against a destination the test
// names. The step the app registers reads the compensation constant and no production path can point it anywhere
// else, so a test which needs the pools to arrive somewhere has to build the gate itself.
func unwindGate(a *app.App, target string) activation.Gate {
	return activation.NewGate(
		func() activation.DisableList { return a.CircuitBreakerKeeper.DisableList },
		func(ctx sdk.Context) error { return app.UnwindDrainedPools(&a.AppKeepers, ctx, target) },
	)
}

// activateCollecting runs the step through the gate and reports what it logged: the errors by message, those same
// lines with their key and value pairs, and the pools it said it closed, in the order it said so.
func activateCollecting(t *testing.T, a *app.App, ctx sdk.Context, target string) (errs, details []string, unwound []uint64) {
	t.Helper()

	armGate(t, a, ctx, ctx.BlockHeight())
	gate := unwindGate(a, target)
	gate.MaybeActivate(ctx.WithLogger(errorRecorder{
		Logger: ctx.Logger(), errs: &errs, details: &details, unwound: &unwound,
	}))
	require.True(t, gate.IsActive(ctx))

	return errs, details, unwound
}

func requirePoolGone(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64) {
	t.Helper()
	_, err := a.GAMMKeeper.GetPoolAndPoke(ctx, poolID)
	require.ErrorAs(t, err, &gammtypes.PoolDoesNotExistError{}, "pool %d", poolID)
}

// requireNothingMoved is what every refused compensation address has to leave behind: the pool open, its balance
// where it was, the holders untouched, the liquidity counter unchanged and the stream stopped all the same.
func requireNothingMoved(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64, poolAddr sdk.AccAddress, balancesBefore sdk.Coins, outs []unwindShareOut, holdersBefore map[string]string, liquidityBefore sdk.Coins) {
	t.Helper()

	_, err := a.GAMMKeeper.GetPoolAndPoke(ctx, poolID)
	require.NoError(t, err, "no pool is closed")
	require.Equal(t, balancesBefore, a.BankKeeper.GetAllBalances(ctx, poolAddr), "nothing moves")
	require.Equal(t, holdersBefore, holderBalances(a, ctx, outs))
	require.Equal(t, liquidityBefore.String(), a.GAMMKeeper.GetTotalLiquidity(ctx).String())

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx), "the stream stops all the same")
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// breakPoolRecord overwrites a stored pool with bytes which are not a pool. It is the one failure the unwind can
// hit before it has written anything, so it is how a pool is forced to fail without reaching into the step.
func breakPoolRecord(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64) {
	t.Helper()

	store := ctx.KVStore(a.GetKey(gammtypes.StoreKey))
	key := gammtypes.GetKeyPrefixPools(poolID)
	require.True(t, store.Has(key), "pool %d", poolID)
	store.Set(key, []byte{0xff})
}

// breakAccountRecord overwrites a stored account with bytes which are not an account. The account keeper panics
// rather than erroring on a record it cannot decode, which is the one way reading the destination can fail.
func breakAccountRecord(t *testing.T, a *app.App, ctx sdk.Context, addr sdk.AccAddress) {
	t.Helper()

	key := append([]byte{}, authtypes.AddressStoreKeyPrefix.Bytes()...)
	key = append(key, addr...)
	store := ctx.KVStore(a.GetKey(authtypes.StoreKey))
	require.True(t, store.Has(key), "the account is meant to be stored under this key")
	store.Set(key, []byte{0xff})

	require.Panics(t, func() { a.AccountKeeper.GetAccount(ctx, addr) },
		"the injected condition must really panic")
}

// breakAcceptedTokens overwrites an OTC buyback accepted token with bytes which are not one, so that reading them
// back fails. That read is the last thing an unwind does, which makes it the way to force a pool to fail after it
// has already moved its balance and deleted itself.
func breakAcceptedTokens(t *testing.T, a *app.App, ctx sdk.Context) {
	t.Helper()

	key := make([]byte, 0, len(otcbuybacktypes.AcceptedTokensKeyPrefix)+len(unwindQuote))
	key = append(append(key, otcbuybacktypes.AcceptedTokensKeyPrefix...), unwindQuote...)
	ctx.KVStore(a.GetKey(otcbuybacktypes.StoreKey)).Set(key, []byte{0xff})

	_, err := a.OTCBuybackKeeper.GetAllAcceptedTokens(ctx)
	require.Error(t, err, "the injected condition must really fail the read")
}

// breakStreamReferences files a stream id naming no stream under the active stream list. Walking that list panics,
// which is the one way the stream stop can fail that an error return does not cover.
func breakStreamReferences(t *testing.T, a *app.App, ctx sdk.Context) {
	t.Helper()

	const ghostStreamID = uint64(4242)
	writeStream(t, a, ctx, ghostStreamID, 0, ctx.BlockTime().Add(-time.Minute))

	key := append([]byte{}, streamertypes.KeyPrefixPeriodStream...)
	key = append(key, streamertypes.KeyIndexSeparator...)
	key = append(key, sdk.Uint64ToBigEndian(ghostStreamID)...)
	ctx.KVStore(a.GetKey(streamertypes.StoreKey)).Delete(key)

	require.Panics(t, func() { a.StreamerKeeper.GetActiveStreams(ctx) },
		"the injected condition must really panic")
}

// relocatePool rewrites a pool record to name the given account and moves the pool's balances there. Three of the
// six drained pools hold their balances in a 32 byte account, from the address form gamm used when they were
// created, and this is how that shape is put in front of the guard.
func relocatePool(t *testing.T, a *app.App, ctx sdk.Context, poolID uint64, bech string) sdk.AccAddress {
	t.Helper()

	moved := sdk.MustAccAddressFromBech32(bech)
	pool, err := a.GAMMKeeper.GetPoolAndPoke(ctx, poolID)
	require.NoError(t, err)
	balancerPool, ok := pool.(*balancer.Pool)
	require.True(t, ok)

	was := balancerPool.GetAddress()
	balancerPool.Address = bech
	bz, err := a.GAMMKeeper.MarshalPool(balancerPool)
	require.NoError(t, err)
	ctx.KVStore(a.GetKey(gammtypes.StoreKey)).Set(gammtypes.GetKeyPrefixPools(poolID), bz)
	require.NoError(t, a.BankKeeper.SendCoins(ctx, was, moved, a.BankKeeper.GetAllBalances(ctx, was)))

	return moved
}

// The whole point of the step: the pool's balance is moved out of reach, the pool is closed and the stream which
// pays its lockers ends, all in one block. The destination is an account with a public key on record, which is the
// only kind the guard takes, so this is the positive case of the guard as well.
func TestActivationUnwindsThePoolAndStopsItsStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)
	require.NotNil(t, a.AccountKeeper.GetAccount(ctx, to).GetPubKey())

	poolAddr, outs := unwindTestPool(t, a, ctx, gatedPoolID)
	writeRunningStream(t, a, ctx)
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1)

	moved := assetBalances(a, ctx, poolAddr)
	holdersBefore := holderBalances(a, ctx, outs)
	locksBefore := shareLocks(a, ctx, gatedPoolID)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Empty(t, errs)
	require.Equal(t, []uint64{gatedPoolID}, unwound)

	requirePoolGone(t, a, ctx, gatedPoolID)
	require.True(t, assetBalances(a, ctx, poolAddr).IsZero())
	require.Equal(t, moved.String(), assetBalances(a, ctx, to).String())
	require.Equal(t, holdersBefore, holderBalances(a, ctx, outs), "the shares stay with their holders")
	require.Equal(t, locksBefore, shareLocks(a, ctx, gatedPoolID))

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// All six drained pools, in the order the list names them, each moved to the one compensation address.
func TestActivationUnwindsEverySixPoolInOrder(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	moved := sdk.NewCoins()
	for _, id := range app.DrainedPoolIDs {
		poolAddr, _ := unwindTestPool(t, a, ctx, id)
		moved = moved.Add(assetBalances(a, ctx, poolAddr)...)
	}
	writeRunningStream(t, a, ctx)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Empty(t, errs)
	require.Equal(t, app.DrainedPoolIDs, unwound)

	for _, id := range app.DrainedPoolIDs {
		requirePoolGone(t, a, ctx, id)
		require.True(t, assetBalances(a, ctx, gammtypes.NewPoolAddress(id)).IsZero(), "pool %d", id)
	}
	require.Equal(t, moved.String(), assetBalances(a, ctx, to).String())
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
}

// The stream pays about 388K DYM a day to the lockers of pool 70's shares. If stopping it hung on the unwind, then
// anyone who could block the pool would be paid for doing so, which is why the stop is on its own.
func TestActivationStopsTheStreamEvenWhenTheUnwindFails(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, gatedPoolID)
	writeRunningStream(t, a, ctx)
	breakPoolRecord(t, a, ctx, gatedPoolID)
	balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{poolDiscardedLog}, errs)
	require.Empty(t, unwound)

	require.Equal(t, balancesBefore, a.BankKeeper.GetAllBalances(ctx, poolAddr),
		"the pool is left frozen rather than half moved")
	require.True(t, assetBalances(a, ctx, to).IsZero())

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// The same the other way round: the stop gets a cache of its own too, so a stop which panics leaves the pools
// unwound. A stop which only errors is covered below, on a stream id which names nothing.
func TestActivationKeepsTheUnwindsWhenTheStreamStopPanics(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, gatedPoolID)
	moved := assetBalances(a, ctx, poolAddr)
	writeRunningStream(t, a, ctx)
	breakStreamReferences(t, a, ctx)

	errs, details, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{streamStopDiscardedLog}, errs)
	require.Contains(t, details[0], "panic:")
	require.Equal(t, []uint64{gatedPoolID}, unwound)

	requirePoolGone(t, a, ctx, gatedPoolID)
	require.Equal(t, moved.String(), assetBalances(a, ctx, to).String(), "the pool's unwind stands")

	stream, err := a.StreamerKeeper.GetStreamByID(ctx, app.PoolStreamID)
	require.NoError(t, err)
	require.True(t, stream.DistributedCoins.IsZero())
	require.Empty(t, a.StreamerKeeper.GetFinishedStreams(ctx), "and the stream the stop could not reach still runs")
}

// The stream outlives its pool either way round: a pool already gone is no reason to leave it paying.
func TestActivationStopsTheStreamWhenThePoolIsGone(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	writeRunningStream(t, a, ctx)
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Empty(t, errs)
	require.Empty(t, unwound, "there is no pool to close on this chain")

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// A stream id which names nothing is logged and costs the pools nothing.
func TestActivationReportsAMissingStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, gatedPoolID)
	moved := assetBalances(a, ctx, poolAddr)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{streamStopDiscardedLog}, errs)
	require.Equal(t, []uint64{gatedPoolID}, unwound)

	requirePoolGone(t, a, ctx, gatedPoolID)
	require.Equal(t, moved.String(), assetBalances(a, ctx, to).String(), "the pool's unwind stands")
}

// Each pool gets its own cache, so the one which cannot be closed does not cost the others theirs.
func TestActivationUnwindsTheOtherPoolsWhenOneFails(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, gatedPoolID)
	otherAddr, _ := unwindTestPool(t, a, ctx, gatedOtherPoolID)
	writeRunningStream(t, a, ctx)

	balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)
	otherMoved := assetBalances(a, ctx, otherAddr)
	breakPoolRecord(t, a, ctx, gatedPoolID)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{poolDiscardedLog}, errs)
	require.Equal(t, []uint64{gatedOtherPoolID}, unwound)

	require.Equal(t, balancesBefore, a.BankKeeper.GetAllBalances(ctx, poolAddr))
	requirePoolGone(t, a, ctx, gatedOtherPoolID)
	require.Equal(t, otherMoved.String(), assetBalances(a, ctx, to).String(),
		"only the pool which closed was moved")
}

// A pool which fails once it has already moved its balance has to come back exactly as it was, which is what the
// per-pool cache is for.
func TestActivationRollsBackAPoolWhichFailsPartWayThrough(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, outs := unwindTestPool(t, a, ctx, gatedPoolID)
	writeRunningStream(t, a, ctx)
	require.NoError(t, a.OTCBuybackKeeper.SetAcceptedToken(ctx, unwindQuote, otcbuybacktypes.TokenData{
		PoolId: gatedPoolID, LastAveragePrice: math.LegacyOneDec(),
	}))
	breakAcceptedTokens(t, a, ctx)

	pool, err := a.GAMMKeeper.GetPoolAndPoke(ctx, gatedPoolID)
	require.NoError(t, err)
	bookBefore := pool.GetTotalPoolLiquidity(ctx)
	sharesBefore := pool.GetTotalShares()
	balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)
	holdersBefore := holderBalances(a, ctx, outs)
	locksBefore := shareLocks(a, ctx, gatedPoolID)
	liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{poolDiscardedLog}, errs)
	require.Empty(t, unwound)

	pool, err = a.GAMMKeeper.GetPoolAndPoke(ctx, gatedPoolID)
	require.NoError(t, err, "the pool is still there")
	require.Equal(t, bookBefore, pool.GetTotalPoolLiquidity(ctx))
	require.Equal(t, sharesBefore, pool.GetTotalShares())
	require.Equal(t, balancesBefore, a.BankKeeper.GetAllBalances(ctx, poolAddr), "the balance the unwind moved is back")
	require.Equal(t, holdersBefore, holderBalances(a, ctx, outs))
	require.Equal(t, locksBefore, shareLocks(a, ctx, gatedPoolID))
	require.Equal(t, liquidityBefore.String(), a.GAMMKeeper.GetTotalLiquidity(ctx).String())
	require.Contains(t, feeTokenDenoms(a, ctx), unwindQuote, "the fee route is back with the pool")
	require.True(t, assetBalances(a, ctx, to).IsZero())

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx), "the stream stops whatever the pool did")
}

// A send to the wrong address cannot be undone, so an address the chain cannot confirm somebody holds the key to
// moves nothing and closes nothing. The stream still stops: leaving it paying the lockers of a pool nobody can exit
// helps no one.
func TestActivationRefusesAnUnusableCompensationAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		// reason is the part of the logged line which says which rule refused the address
		reason string
		addr   func(t *testing.T, a *app.App, ctx sdk.Context) string
	}{
		{
			name:   "undecided",
			reason: "parse compensation address",
			addr:   func(*testing.T, *app.App, sdk.Context) string { return "" },
		},
		{
			name:   "not an address",
			reason: "parse compensation address",
			addr:   func(*testing.T, *app.App, sdk.Context) string { return "dym1thisisnotanaddress" },
		},
		{
			name:   "an account of another chain",
			reason: "parse compensation address",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				foreign, err := bech32.ConvertAndEncode("cosmos", accountWithPubKey(t, a, ctx, "foreign"))
				require.NoError(t, err)
				return foreign
			},
		},
		{
			name:   "the zero address",
			reason: "is the zero address",
			addr: func(*testing.T, *app.App, sdk.Context) string {
				return sdk.AccAddress(make([]byte, 20)).String()
			},
		},
		{
			name:   "a module account the bank blocks",
			reason: "blocked from receiving funds",
			addr: func(_ *testing.T, a *app.App, _ sdk.Context) string {
				return a.AccountKeeper.GetModuleAddress(incentivestypes.ModuleName).String()
			},
		},
		{
			// txfees is let through the bank's block list so that it can be funded, and its epoch hook burns the fee
			// denom it holds, so pools sent there would be destroyed rather than kept
			name:   "a module account the bank lets through",
			reason: "is a module account",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				to := a.AccountKeeper.GetModuleAccount(ctx, txfeestypes.ModuleName).GetAddress()
				require.False(t, a.BankKeeper.BlockedAddr(to), "txfees is meant to be unblocked")
				return to.String()
			},
		},
		{
			name:   "the account of a pool which is not being unwound",
			reason: "is a module account",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				other := createUnwindPool(t, a, ctx, unwindOtherPoolID, sdk.NewCoins(unwindBookBase, unwindBookQuote))
				require.NotNil(t, a.AccountKeeper.GetAccount(ctx, other), "the pool account is meant to exist")
				return other.String()
			},
		},
		{
			name:   "an address with no account on chain",
			reason: "has no account on chain",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				never := unwindHolder(4242)
				require.Nil(t, a.AccountKeeper.GetAccount(ctx, never))
				return never.String()
			},
		},
		{
			name:   "an account which has never signed",
			reason: "has no public key on record",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				return accountWithoutPubKey(t, a, ctx, "received only").String()
			},
		},
		{
			// the one shape the public key rule would wave through: a 32 byte account the chain derived itself,
			// carrying a public key nobody ever signed with
			name:   "a group policy account with a public key on record",
			reason: "is not a 20 byte account address",
			addr: func(t *testing.T, a *app.App, ctx sdk.Context) string {
				policy := groupPolicyAccount(t, a, ctx)
				require.Len(t, policy.Bytes(), 32)

				account := a.AccountKeeper.GetAccount(ctx, policy)
				require.NotNil(t, account)
				require.NotNil(t, account.GetPubKey(), "the public key rule is meant not to catch this")
				_, isModule := account.(sdk.ModuleAccountI)
				require.False(t, isModule, "and nor is the module account rule")
				require.False(t, a.BankKeeper.BlockedAddr(policy), "and nor is the bank's block list")

				return policy.String()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := apptesting.Setup(t)
			ctx := unwindCtx(a, app.MainnetChainID)

			poolAddr, outs := unwindTestPool(t, a, ctx, gatedPoolID)
			writeRunningStream(t, a, ctx)
			target := tc.addr(t, a, ctx)

			balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)
			holdersBefore := holderBalances(a, ctx, outs)
			liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

			errs, details, unwound := activateCollecting(t, a, ctx, target)
			require.Equal(t, []string{compensationRefusedLog}, errs)
			require.Empty(t, unwound)
			require.Contains(t, details[0], tc.reason)

			requireNothingMoved(t, a, ctx, gatedPoolID, poolAddr, balancesBefore, outs, holdersBefore, liquidityBefore)
		})
	}
}

// Reading the destination is the one part of the step which can panic rather than error: the account keeper panics
// on a record it cannot decode. That panic may not cost the stream its stop either, which is why the check runs in a
// cache of its own.
func TestActivationStopsTheStreamWhenTheCompensationCheckPanics(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, outs := unwindTestPool(t, a, ctx, gatedPoolID)
	writeRunningStream(t, a, ctx)
	breakAccountRecord(t, a, ctx, to)

	balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)
	holdersBefore := holderBalances(a, ctx, outs)
	liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

	errs, details, unwound := activateCollecting(t, a, ctx, to.String())
	require.Equal(t, []string{compensationRefusedLog}, errs)
	require.Empty(t, unwound)
	require.Contains(t, details[0], "panic:")

	requireNothingMoved(t, a, ctx, gatedPoolID, poolAddr, balancesBefore, outs, holdersBefore, liquidityBefore)
}

// Every one of the six, not only the first: a drained pool's own account is not a place to move it to. The pool
// manager opens a pool's account as a module account, so that is the rule which refuses it.
func TestActivationRefusesADrainedPoolsOwnAccount(t *testing.T) {
	for _, id := range app.DrainedPoolIDs {
		t.Run(fmt.Sprintf("pool %d", id), func(t *testing.T) {
			a := apptesting.Setup(t)
			ctx := unwindCtx(a, app.MainnetChainID)

			poolAddr, outs := unwindTestPool(t, a, ctx, id)
			writeRunningStream(t, a, ctx)

			balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)
			holdersBefore := holderBalances(a, ctx, outs)
			liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

			errs, details, unwound := activateCollecting(t, a, ctx, poolAddr.String())
			require.Equal(t, []string{compensationRefusedLog}, errs)
			require.Empty(t, unwound)
			require.Contains(t, details[0], "is a module account")

			requireNothingMoved(t, a, ctx, id, poolAddr, balancesBefore, outs, holdersBefore, liquidityBefore)
		})
	}

	// On mainnet, pools 2, 5 and 9 hold their balances in a 32 byte account from an older gamm address form, which
	// is not the address the pool id derives to. A guard which compared against derived addresses would wave those
	// three through, so the real mainnet account of pool 2 is what is put in front of it here, in both shapes an
	// account at such an address can have. The 20 byte rule refuses both of them on their length, before anything
	// about the account itself is read, so both shapes pin that one reason.
	for _, shape := range []struct {
		name   string
		reason string
		// as puts the relocated address into the shape being covered, over the account the bank opened there
		as func(t *testing.T, a *app.App, ctx sdk.Context, addr sdk.AccAddress)
	}{
		{
			// what mainnet holds: the pool manager opens a pool's account as a module account, at whichever
			// address form was in use when the pool was created
			name:   "a 32 byte pool account of the older address form",
			reason: "is not a 20 byte account address",
			as: func(t *testing.T, a *app.App, ctx sdk.Context, addr sdk.AccAddress) {
				opened := a.AccountKeeper.GetAccount(ctx, addr)
				require.NotNil(t, opened)
				a.AccountKeeper.SetAccount(ctx, authtypes.NewModuleAccount(
					authtypes.NewBaseAccount(addr, nil, opened.GetAccountNumber(), opened.GetSequence()),
					gammtypes.ModuleNameFromPoolId(gatedOtherPoolID)))
			},
		},
		{
			name:   "a 32 byte pool account which is no module account",
			reason: "is not a 20 byte account address",
			as:     func(*testing.T, *app.App, sdk.Context, sdk.AccAddress) {},
		},
	} {
		t.Run(shape.name, func(t *testing.T) {
			a := apptesting.Setup(t)
			ctx := unwindCtx(a, app.MainnetChainID)

			_, outs := unwindTestPool(t, a, ctx, gatedOtherPoolID)
			legacy := relocatePool(t, a, ctx, gatedOtherPoolID, mainnetPoolAccounts[gatedOtherPoolID])
			require.Len(t, legacy.Bytes(), 32)
			require.NotEqual(t, gammtypes.NewPoolAddress(gatedOtherPoolID).String(), legacy.String(),
				"deriving the account from the pool id gives a different address, which is the hole this covers")
			shape.as(t, a, ctx, legacy)
			writeRunningStream(t, a, ctx)

			balancesBefore := a.BankKeeper.GetAllBalances(ctx, legacy)
			require.False(t, balancesBefore.IsZero(), "the pool is meant to hold its balance in the relocated account")
			holdersBefore := holderBalances(a, ctx, outs)
			liquidityBefore := a.GAMMKeeper.GetTotalLiquidity(ctx)

			errs, details, unwound := activateCollecting(t, a, ctx, legacy.String())
			require.Equal(t, []string{compensationRefusedLog}, errs)
			require.Empty(t, unwound)
			require.Contains(t, details[0], shape.reason)

			requireNothingMoved(t, a, ctx, gatedOtherPoolID, legacy, balancesBefore, outs, holdersBefore, liquidityBefore)
		})
	}
}

// Pool and stream ids are per chain, so anywhere other than mainnet they name unrelated state and nothing at all
// may be touched.
func TestActivationUnwindsNothingOnOtherChains(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)
	to := compensationStandIn(t, a, ctx)

	poolAddr, _ := unwindTestPool(t, a, ctx, gatedPoolID)
	writeRunningStream(t, a, ctx)
	balancesBefore := a.BankKeeper.GetAllBalances(ctx, poolAddr)

	errs, _, unwound := activateCollecting(t, a, ctx, to.String())
	require.Empty(t, errs)
	require.Empty(t, unwound)

	_, err := a.GAMMKeeper.GetPoolAndPoke(ctx, gatedPoolID)
	require.NoError(t, err)
	require.Equal(t, balancesBefore, a.BankKeeper.GetAllBalances(ctx, poolAddr))
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1)
}

// The step as the app registers it, driven by the app's own BeginBlocker at the height a sentinel names.
//
// The test app is normally built on a test chain id, and the EVM keeper keeps the numeric part of the chain id from
// InitChain and panics on any later block which disagrees with it, so the whole app has to be built on the mainnet
// chain id from the start rather than handed a mainnet context.
//
// What this pins is the wiring and not the move: the stream stop lives inside the unwind step, so a stream which
// ends at the activation height is the proof the step is registered and ran. Where the pools go hangs on the
// compensation constant, which the guard tests above cover on their own.
func TestBeginBlockerRunsTheUnwindStepOnMainnet(t *testing.T) {
	was := apptesting.TestChainID
	apptesting.TestChainID = app.MainnetChainID
	t.Cleanup(func() { apptesting.TestChainID = was })

	a := apptesting.Setup(t)
	ctx := unwindCtx(a, app.MainnetChainID)

	writeRunningStream(t, a, ctx)
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1)

	const activationHeight = int64(5)
	armGate(t, a, ctx, activationHeight)

	runBlocks(t, a, ctx, 2, activationHeight-1, time.Minute)
	require.False(t, a.ActivationGate.IsActive(ctx))
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1,
		"nothing runs before the height the sentinel names")

	runBlocks(t, a, ctx, activationHeight, activationHeight+1, time.Minute)

	require.True(t, a.ActivationGate.IsActive(ctx))
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

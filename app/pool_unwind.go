package app

import (
	"errors"
	"fmt"
	"slices"

	sdk "github.com/cosmos/cosmos-sdk/types"
	gammtypes "github.com/osmosis-labs/osmosis/v15/x/gamm/types"
	poolmanagertypes "github.com/osmosis-labs/osmosis/v15/x/poolmanager/types"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	otcbuybacktypes "github.com/dymensionxyz/dymension/v3/x/otcbuyback/types"
	streamertypes "github.com/dymensionxyz/dymension/v3/x/streamer/types"
)

const (
	// mainnetChainID is the only chain on which the pool and stream ids below name the pools the exploit drained; on
	// every other chain they are unrelated pools, so the step has to check the chain it is running on.
	mainnetChainID = "dymension_1100-1"

	// The pools whose accounts were emptied of their bridged-token side while their books still report it. An exit
	// pays out of the account, so every exit from them reverts and the shares cannot be redeemed any other way.
	poolDymUsdcInjective = uint64(70)
	poolDymUsdcNoble     = uint64(2)
	poolDymUsdt          = uint64(5)
	poolKasUsdcNoble     = uint64(65)
	poolUsdcNobleUsdt    = uint64(28)
	poolDymWeth          = uint64(9)

	// poolStreamID pays the gauge whose lockers hold shares of poolDymUsdcInjective.
	poolStreamID = uint64(10)

	// compensationAddress collects what the drained pool accounts really hold. The providers are paid from it off
	// chain, through a claim page which works out what each of them is owed from the state of the block before the
	// activation, so the shares and the locks are left standing as the record of who is owed what.
	compensationAddress = "dym1fvfk2937hm0tx3g259u8jxr3nucsutv034u3cp"
)

// zeroAddress is the 20 byte account of all zeroes, which is where a destination that was blanked out or copied from
// an empty EVM address lands.
var zeroAddress = sdk.AccAddress(make([]byte, 20))

// drainedPoolIDs is the unwind order. It is fixed rather than derived so that every validator closes the same pools
// in the same sequence.
var drainedPoolIDs = []uint64{
	poolDymUsdcInjective,
	poolDymUsdcNoble,
	poolDymUsdt,
	poolKasUsdcNoble,
	poolUsdcNobleUsdt,
	poolDymWeth,
}

// unwindDrainedPoolsStep is the step the activation gate is given. The destination is the constant above and no
// other caller exists, so nothing in a running chain can point the pools anywhere else.
func (a *AppKeepers) unwindDrainedPoolsStep(ctx sdk.Context) error {
	return a.unwindDrainedPools(ctx, compensationAddress)
}

// unwindDrainedPools moves what the drained pools really hold to the compensation address, closes them and stops the
// stream which pays the lockers of pool 70. It runs once, at the activation height.
//
// The guard on the destination, every pool and the stream stop each get their own cache. The guard only reads, but an
// account record which does not decode panics out of the account keeper, and that panic would otherwise cost the
// stream its stop. A pool which cannot be closed leaves the others alone and the chain keeps the frozen pool rather
// than a half moved one, and the stream stops whatever the pools did, so that blocking a pool cannot keep its stream
// paying. The step itself never reports an error: an activation which the gate logged as discarded would still have
// flipped the rules on, and a pool left behind is not a reason to halt.
func (a *AppKeepers) unwindDrainedPools(ctx sdk.Context, target string) error {
	if ctx.ChainID() != mainnetChainID {
		return nil
	}

	var to sdk.AccAddress
	err := activation.ApplyInCache(ctx, func(guardCtx sdk.Context) (err error) {
		to, err = a.compensationAccount(guardCtx, target)
		return err
	})
	if err != nil {
		ctx.Logger().Error("Pool unwind skipped, the compensation address cannot receive the pools.",
			"height", ctx.BlockHeight(), "error", err)
	} else {
		for _, id := range drainedPoolIDs {
			poolErr := activation.ApplyInCache(ctx, func(poolCtx sdk.Context) error {
				return a.unwindPool(poolCtx, id, to)
			})
			if poolErr != nil {
				ctx.Logger().Error("Pool unwind discarded.", "height", ctx.BlockHeight(), "pool", id, "error", poolErr)
			}
		}
	}

	err = activation.ApplyInCache(ctx, func(streamCtx sdk.Context) error {
		return a.stopStream(streamCtx, poolStreamID)
	})
	if err != nil {
		ctx.Logger().Error("Stream stop discarded.", "height", ctx.BlockHeight(), "stream", poolStreamID, "error", err)
	}
	return nil
}

// compensationAccount is the one account every drained pool is moved to. It fails closed: unless the chain itself can
// confirm that the target is an account somebody holds the key to, nothing moves at all, because a send to the wrong
// place cannot be undone.
func (a *AppKeepers) compensationAccount(ctx sdk.Context, target string) (sdk.AccAddress, error) {
	to, err := sdk.AccAddressFromBech32(target)
	if err != nil {
		return nil, fmt.Errorf("parse compensation address %q: %w", target, err)
	}
	// a 32 byte address names an account the chain derives itself, a group policy account or one of the older pool
	// accounts, and a group policy account is a plain account which carries a public key without anybody having
	// signed, so the public key rule below would not prove that a person holds its key
	if len(to) != len(zeroAddress) {
		return nil, fmt.Errorf("compensation address %s is not a 20 byte account address", to)
	}
	if to.Equals(zeroAddress) {
		return nil, fmt.Errorf("compensation address %s is the zero address", to)
	}
	if a.BankKeeper.BlockedAddr(to) {
		return nil, fmt.Errorf("compensation address %s is blocked from receiving funds", to)
	}

	account := a.AccountKeeper.GetAccount(ctx, to)
	if account == nil {
		return nil, fmt.Errorf("compensation address %s has no account on chain", to)
	}
	if _, isModule := account.(sdk.ModuleAccountI); isModule {
		return nil, fmt.Errorf("compensation address %s is a module account", to)
	}
	// a public key is on record once the account has signed something, and for a 20 byte account that is the chain's
	// only evidence that somebody controls it; a mistyped address is just as valid as the one meant, and what is sent
	// to it is unrecoverable
	if account.GetPubKey() == nil {
		return nil, fmt.Errorf("compensation address %s has no public key on record, so nobody is known to hold its key", to)
	}
	return to, nil
}

// unwindPool moves the whole balance the pool account really holds of the denoms its book names to the compensation
// address and closes the pool. The shares and the locks on them are left exactly as they are: they are the record
// the off chain claim is computed from, and burning them would destroy it.
//
// It is written to be all or nothing: the caller runs it in a cache, and any error leaves the pool exactly as it was.
func (a *AppKeepers) unwindPool(ctx sdk.Context, poolID uint64, to sdk.AccAddress) error {
	var missing gammtypes.PoolDoesNotExistError
	pool, err := a.GAMMKeeper.GetPoolAndPoke(ctx, poolID)
	switch {
	case errors.As(err, &missing):
		// already unwound, or never existed on this chain: nothing to do and nothing wrong
		return nil
	case err != nil:
		return err
	}

	// a denom the pool does not trade was sent to the account by somebody and is not the pool's to move
	poolAddr := pool.GetAddress()
	book := pool.GetTotalPoolLiquidity(ctx)
	moved := sdk.NewCoins()
	for _, coin := range book {
		if held := a.BankKeeper.GetBalance(ctx, poolAddr, coin.Denom); held.IsPositive() {
			moved = moved.Add(held)
		}
	}
	if !moved.IsZero() {
		if err := a.BankKeeper.SendCoins(ctx, poolAddr, to, moved); err != nil {
			return fmt.Errorf("move pool %d to the compensation address: %w", poolID, err)
		}
	}

	// the counter tracks what the books claim, so it has to come down by the book amounts and not by the real ones,
	// or an export and re-import of the chain would compute a different total
	a.GAMMKeeper.RecordTotalLiquidityDecrease(ctx, book)
	if err := a.GAMMKeeper.DeletePool(ctx, poolID); err != nil {
		return fmt.Errorf("delete pool %d: %w", poolID, err)
	}

	// the ante handler takes a fee in any registered fee token and values it by the route the registration names. A
	// route through a pool which is gone cannot be valued, so the registration has to go with the pool, or fees would
	// be accepted in a denom the chain can no longer price.
	for _, feeToken := range a.TxFeesKeeper.GetFeeTokens(ctx) {
		if slices.ContainsFunc(feeToken.Route, func(hop poolmanagertypes.SwapAmountInRoute) bool {
			return hop.PoolId == poolID
		}) {
			a.TxFeesKeeper.DeleteFeeToken(ctx, feeToken.Denom)
		}
	}

	if err := a.dropAcceptedTokensOfPool(ctx, poolID); err != nil {
		return err
	}

	ctx.Logger().Info("Unwound a drained pool.", "pool", poolID, "moved", moved)
	return nil
}

// dropAcceptedTokensOfPool stops the OTC buyback module from pricing a token through a pool which is about to be
// gone. Its price update runs every block and would log an error on each of them.
func (a *AppKeepers) dropAcceptedTokensOfPool(ctx sdk.Context, poolID uint64) error {
	accepted, err := a.OTCBuybackKeeper.GetAllAcceptedTokens(ctx)
	if err != nil {
		return fmt.Errorf("read otc buyback accepted tokens: %w", err)
	}

	kept := make([]otcbuybacktypes.AcceptedToken, 0, len(accepted))
	for _, token := range accepted {
		if token.TokenData.PoolId != poolID {
			kept = append(kept, token)
		}
	}
	if len(kept) == len(accepted) {
		return nil
	}

	if err := a.OTCBuybackKeeper.SetAcceptedTokens(ctx, kept); err != nil {
		return fmt.Errorf("rewrite otc buyback accepted tokens: %w", err)
	}
	return nil
}

// stopStream ends a stream so that it pays out nothing more.
//
// The reference list the stream is filed under decides how it is taken off, not the stream's own state: a stream
// whose start time has passed while it is still filed as upcoming reports itself active, and taking it off the
// active list it was never on errors. Being on neither list is the state of a stream which paid its last epoch and
// of one governance terminated earlier, and there is nothing left to stop in either.
func (a *AppKeepers) stopStream(ctx sdk.Context, streamID uint64) error {
	stream, err := a.StreamerKeeper.GetStreamByID(ctx, streamID)
	if err != nil {
		return err
	}

	filedAs := func(streams []streamertypes.Stream) bool {
		return slices.ContainsFunc(streams, func(s streamertypes.Stream) bool { return s.Id == streamID })
	}
	switch {
	case filedAs(a.StreamerKeeper.GetActiveStreams(ctx)):
		err = a.StreamerKeeper.MoveActiveStreamToFinishedStream(ctx, *stream)
	case filedAs(a.StreamerKeeper.GetUpcomingStreams(ctx)):
		err = a.StreamerKeeper.MoveUpcomingStreamToFinishedStream(ctx, *stream)
	default:
		return nil
	}
	if err != nil {
		return err
	}

	ctx.Logger().Info("Stopped the stream of an unwound pool.", "height", ctx.BlockHeight(), "stream", streamID)
	return nil
}

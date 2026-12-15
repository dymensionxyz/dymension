package app

// The tests of this package live in app_test, because the test app they run on is built by a package which itself
// imports this one. These aliases are what lets those tests reach the parts of the activation which are not meant
// to be callable from anywhere else.

import sdk "github.com/cosmos/cosmos-sdk/types"

const (
	MainnetChainID      = mainnetChainID
	PoolStreamID        = poolStreamID
	CompensationAddress = compensationAddress
)

var (
	DrainedPoolIDs = drainedPoolIDs

	// UnwindDrainedPools takes the destination the registered step reads from the compensation constant, so that a
	// test can run the whole step against an address of its own while the constant is still undecided.
	UnwindDrainedPools = func(a *AppKeepers, ctx sdk.Context, target string) error {
		return a.unwindDrainedPools(ctx, target)
	}
	UnwindPool = func(a *AppKeepers, ctx sdk.Context, poolID uint64, to sdk.AccAddress) error {
		return a.unwindPool(ctx, poolID, to)
	}
	StopStream = func(a *AppKeepers, ctx sdk.Context, streamID uint64) error {
		return a.stopStream(ctx, streamID)
	}
)

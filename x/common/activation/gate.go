// Package activation gates the consensus rule changes of a release which is rolled out to validators one by one.
// Until the gate opens the binary must produce the exact same blocks as the previous release, so the signal cannot
// be a new store, a new msg or a param: it is a well known entry in the x/circuit disable list, which already exists
// and already accepts arbitrary strings. Every node derives the activation height from committed state, so they all
// switch over in the same block.
package activation

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"cosmossdk.io/collections"
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	// SentinelPrefix is followed by the base 10 activation height. It is not a valid msg type url, so tripping it
	// cannot disable anything.
	SentinelPrefix = "/dymension.v404.activate/"
	// DoneMarker is written once, at the activation height. Its presence is the whole definition of 'active'.
	DoneMarker = "/dymension.v404.activated"
)

// DisableList is the part of the x/circuit keeper's disable list that the gate uses.
type DisableList interface {
	Has(ctx context.Context, key string) (bool, error)
	Set(ctx context.Context, key string) error
	Walk(ctx context.Context, ranger collections.Ranger[string], walkFunc func(key string) (stop bool, err error)) error
}

// Step is one part of the one-off state change which runs at the activation height. Steps are independent of each
// other: each gets its own cache context, so one which breaks discards nothing but its own writes.
type Step func(ctx sdk.Context) error

type Gate struct {
	// the circuit keeper is built after the keepers which hold a gate, so the list is resolved on use
	list  func() DisableList
	steps []Step
}

func NewGate(list func() DisableList, steps ...Step) Gate {
	if list == nil {
		panic("activation gate needs a disable list")
	}
	return Gate{list: list, steps: steps}
}

func (g Gate) IsSet() bool {
	return g.list != nil
}

// IsActive reports whether the new rules are in force. Every behaviour change in the release hangs off this, so it
// is called from tx paths: the read runs on a fresh infinite gas meter, because charging for it would change the
// gas used of txs which the previous release charged nothing for.
func (g Gate) IsActive(ctx sdk.Context) bool {
	active, err := g.list().Has(gasFree(ctx), DoneMarker)
	if err != nil {
		ctx.Logger().Error("Activation marker lookup, treating as inactive.", "error", err)
		return false
	}
	return active
}

// MaybeActivate opens the gate at the height named by a sentinel. Called at the top of BeginBlock, where it must
// never panic or error: a chain halt is worse than a missed activation.
//
// The steps run in order, each in its own cache context, so a step which errors or panics leaves the writes of the
// steps before and after it in place. The marker is written afterwards on the real context whatever the steps did,
// because the rules have to switch on at the same height on every node.
func (g Gate) MaybeActivate(ctx sdk.Context) {
	if g.IsActive(ctx) {
		return
	}
	if !g.sentinelAt(ctx, ctx.BlockHeight()) {
		return
	}

	for i, step := range g.steps {
		if err := ApplyInCache(ctx, step); err != nil {
			ctx.Logger().Error("Activation step discarded.", "height", ctx.BlockHeight(), "step", i, "error", err)
		}
	}

	if err := g.list().Set(ctx, DoneMarker); err != nil {
		ctx.Logger().Error("Activation marker write.", "height", ctx.BlockHeight(), "error", err)
		return
	}
	ctx.Logger().Info("Activated new consensus rules.", "height", ctx.BlockHeight())
}

// sentinelAt reports whether the disable list names h as the activation height. Entries which are not sentinels, or
// whose height does not parse, are ignored.
func (g Gate) sentinelAt(ctx sdk.Context, h int64) bool {
	found := false
	err := g.list().Walk(gasFree(ctx), nil, func(key string) (bool, error) {
		raw, ok := strings.CutPrefix(key, SentinelPrefix)
		if !ok {
			return false, nil
		}
		got, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || got <= 0 || got != h {
			return false, nil
		}
		found = true
		return true, nil
	})
	if err != nil {
		ctx.Logger().Error("Activation sentinel lookup, treating as absent.", "error", err)
		return false
	}
	return found
}

func gasFree(ctx sdk.Context) sdk.Context {
	return ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
}

// ApplyInCache runs f against a cache of ctx and commits the cache only when f neither errors nor panics. It
// exists because osmoutils.ApplyFuncIfNoError re-panics out of gas errors, which a caller in BeginBlock must not do.
func ApplyInCache(ctx sdk.Context, f func(sdk.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	cacheCtx, write := ctx.CacheContext()
	if err = f(cacheCtx); err != nil {
		return err
	}
	write()
	return nil
}

// SentinelKey is the disable list entry which activates the new rules at height h.
func SentinelKey(h int64) string {
	return SentinelPrefix + strconv.FormatInt(h, 10)
}

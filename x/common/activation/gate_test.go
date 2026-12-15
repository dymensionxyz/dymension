package activation_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"cosmossdk.io/collections"
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

// steps write these so that a discarded cache context is observable in the same store as the marker
const (
	stepMarker       = "/test.step.ran"
	stepMarkerBefore = "/test.step.before.ran"
	stepMarkerAfter  = "/test.step.after.ran"
)

func newApp(t *testing.T) (*app.App, sdk.Context) {
	t.Helper()
	a := apptesting.Setup(t)
	return a, a.NewContext(false)
}

func newGate(a *app.App, steps ...activation.Step) activation.Gate {
	return activation.NewGate(func() activation.DisableList {
		return a.CircuitBreakerKeeper.DisableList
	}, steps...)
}

func has(t *testing.T, a *app.App, ctx sdk.Context, key string) bool {
	t.Helper()
	ok, err := a.CircuitBreakerKeeper.DisableList.Has(ctx, key)
	require.NoError(t, err)
	return ok
}

func disableList(t *testing.T, a *app.App, ctx sdk.Context) []string {
	t.Helper()
	var keys []string
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Walk(ctx, nil, func(key string) (bool, error) {
		keys = append(keys, key)
		return false, nil
	}))
	return keys
}

func TestInactiveByDefault(t *testing.T) {
	a, ctx := newApp(t)
	require.False(t, newGate(a).IsActive(ctx))
}

func TestActivatesAtSentinelHeight(t *testing.T) {
	a, ctx := newApp(t)
	g := newGate(a)

	const h = 42
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))

	ctx = ctx.WithBlockHeight(h)
	g.MaybeActivate(ctx)

	require.True(t, has(t, a, ctx, activation.DoneMarker))
	require.True(t, g.IsActive(ctx))
}

func TestIgnoresSentinelForOtherHeights(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sentinel int64
		height   int64
	}{
		{"sentinel in the past", 10, 11},
		{"sentinel in the future", 10, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, ctx := newApp(t)
			g := newGate(a)

			require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(tc.sentinel)))

			ctx = ctx.WithBlockHeight(tc.height)
			g.MaybeActivate(ctx)

			require.False(t, has(t, a, ctx, activation.DoneMarker))
			require.False(t, g.IsActive(ctx))
		})
	}
}

func TestIgnoresUnparsableSentinel(t *testing.T) {
	for _, suffix := range []string{"", "abc", "0", "-5", "9223372036854775808", "1 "} {
		t.Run(suffix, func(t *testing.T) {
			a, ctx := newApp(t)
			g := newGate(a)

			require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelPrefix+suffix))

			// 1 is the height a sentinel of '' or '1 ' would name if the suffix were trimmed
			for _, h := range []int64{0, 1} {
				g.MaybeActivate(ctx.WithBlockHeight(h))
			}

			require.False(t, has(t, a, ctx, activation.DoneMarker))
		})
	}
}

func TestSentinelResetBeforeHeight(t *testing.T) {
	a, ctx := newApp(t)
	g := newGate(a)

	const h = 7
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Remove(ctx, activation.SentinelKey(h)))

	g.MaybeActivate(ctx.WithBlockHeight(h))

	require.False(t, g.IsActive(ctx))
}

func TestStaysActiveAfterSentinelReset(t *testing.T) {
	a, ctx := newApp(t)
	g := newGate(a)

	const h = 7
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))

	g.MaybeActivate(ctx.WithBlockHeight(h))
	require.True(t, g.IsActive(ctx))

	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Remove(ctx, activation.SentinelKey(h)))
	require.True(t, g.IsActive(ctx))
}

func TestBrokenStepKeepsTheOtherStepsWrites(t *testing.T) {
	for _, tc := range []struct {
		name      string
		breakStep func(ctx sdk.Context) error
	}{
		{
			name:      "step returns an error",
			breakStep: func(ctx sdk.Context) error { return errors.New("boom") },
		},
		{
			name:      "step panics",
			breakStep: func(ctx sdk.Context) error { panic("boom") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, ctx := newApp(t)

			const h = 13
			write := func(key string) activation.Step {
				return func(ctx sdk.Context) error {
					return a.CircuitBreakerKeeper.DisableList.Set(ctx, key)
				}
			}
			// the broken step writes before it breaks, so its own write is the one which must be rolled back
			broken := func(ctx sdk.Context) error {
				if err := a.CircuitBreakerKeeper.DisableList.Set(ctx, stepMarker); err != nil {
					return err
				}
				return tc.breakStep(ctx)
			}
			g := newGate(a, write(stepMarkerBefore), broken, write(stepMarkerAfter))

			require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))

			require.NotPanics(t, func() { g.MaybeActivate(ctx.WithBlockHeight(h)) })

			require.True(t, has(t, a, ctx, activation.DoneMarker), "rules must switch on regardless")
			require.True(t, g.IsActive(ctx))
			require.True(t, has(t, a, ctx, stepMarkerBefore), "a step before the broken one must keep its writes")
			require.True(t, has(t, a, ctx, stepMarkerAfter), "a step after the broken one must still run and keep its writes")
			require.False(t, has(t, a, ctx, stepMarker), "the broken step's own writes must be discarded")
		})
	}
}

func TestStepsRunInOrderAndSeeEarlierWrites(t *testing.T) {
	a, ctx := newApp(t)

	var order []int
	g := newGate(a,
		func(ctx sdk.Context) error {
			order = append(order, 0)
			return a.CircuitBreakerKeeper.DisableList.Set(ctx, stepMarkerBefore)
		},
		func(ctx sdk.Context) error {
			order = append(order, 1)
			ok, err := a.CircuitBreakerKeeper.DisableList.Has(ctx, stepMarkerBefore)
			require.NoError(t, err)
			require.True(t, ok, "a committed step must be visible to the next one")
			return nil
		},
	)

	const h = 21
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))

	g.MaybeActivate(ctx.WithBlockHeight(h))

	require.Equal(t, []int{0, 1}, order)
}

func TestStepsRunOnce(t *testing.T) {
	a, ctx := newApp(t)

	runs := 0
	g := newGate(a, func(ctx sdk.Context) error {
		runs++
		return nil
	})

	const h = 5
	require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(h)))

	for _, height := range []int64{h, h, h + 1} {
		g.MaybeActivate(ctx.WithBlockHeight(height))
	}

	require.Equal(t, 1, runs)
}

func TestReadsAreGasFree(t *testing.T) {
	a, ctx := newApp(t)
	g := newGate(a)

	for _, active := range []bool{false, true} {
		meter := storetypes.NewGasMeter(1_000_000)
		require.Equal(t, active, g.IsActive(ctx.WithGasMeter(meter)))
		require.Zero(t, meter.GasConsumed(), "active: %v", active)

		meter = storetypes.NewGasMeter(1_000_000)
		g.MaybeActivate(ctx.WithBlockHeight(1).WithGasMeter(meter))
		require.Zero(t, meter.GasConsumed(), "active: %v", active)

		if !active {
			require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.DoneMarker))
		}
	}
}

func TestNoWritesBeforeActivation(t *testing.T) {
	for _, withSentinel := range []bool{false, true} {
		t.Run("sentinel for an unreached height: "+strconv.FormatBool(withSentinel), func(t *testing.T) {
			a, ctx := newApp(t)
			g := newGate(a, func(ctx sdk.Context) error {
				return a.CircuitBreakerKeeper.DisableList.Set(ctx, stepMarker)
			})

			// a real disabled msg, so the comparison is not against an empty set
			require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, sdk.MsgTypeURL(&banktypes.MsgSend{})))
			if withSentinel {
				require.NoError(t, a.CircuitBreakerKeeper.DisableList.Set(ctx, activation.SentinelKey(1000)))
			}

			before := disableList(t, a, ctx)

			for h := int64(1); h <= 5; h++ {
				g.MaybeActivate(ctx.WithBlockHeight(h))
			}

			require.Equal(t, before, disableList(t, a, ctx))
		})
	}
}

type brokenList struct{}

func (brokenList) Has(context.Context, string) (bool, error) { return false, errors.New("broken") }
func (brokenList) Set(context.Context, string) error         { return errors.New("broken") }
func (brokenList) Walk(context.Context, collections.Ranger[string], func(string) (bool, error)) error {
	return errors.New("broken")
}

func TestUnreadableListIsInactive(t *testing.T) {
	_, ctx := newApp(t)
	g := activation.NewGate(func() activation.DisableList { return brokenList{} })

	require.False(t, g.IsActive(ctx))
	require.NotPanics(t, func() { g.MaybeActivate(ctx.WithBlockHeight(1)) })
}

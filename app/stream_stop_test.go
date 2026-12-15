package app_test

import (
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	bankutil "github.com/cosmos/cosmos-sdk/x/bank/testutil"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/app"
	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	streamertypes "github.com/dymensionxyz/dymension/v3/x/streamer/types"
)

const streamEpochs = uint64(30)

// errorRecorder captures what MaybeActivate logged, which is most of the report an activation step makes: a step
// which errors or panics is logged and nothing else about it is observable.
type errorRecorder struct {
	log.Logger
	errs *[]string
	// details, when set, takes the whole line, key and value pairs included
	details *[]string
	// unwound, when set, collects the pool id of every pool the step reported closing, in the order it reported them
	unwound *[]uint64
}

func (r errorRecorder) Error(msg string, keyVals ...any) {
	*r.errs = append(*r.errs, msg)
	if r.details != nil {
		*r.details = append(*r.details, fmt.Sprint(append([]any{msg, " "}, keyVals...)...))
	}
}

func (r errorRecorder) Info(msg string, keyVals ...any) {
	if r.unwound == nil || msg != unwoundPoolLog {
		return
	}
	for i := 0; i+1 < len(keyVals); i += 2 {
		if id, ok := keyVals[i+1].(uint64); ok && keyVals[i] == "pool" {
			*r.unwound = append(*r.unwound, id)
		}
	}
}

func (r errorRecorder) With(...any) log.Logger { return r }

// writeStream stores a stream with filledEpochs of its epochs already paid. SetStreamWithRefKey files it under the
// reference set its own state names, so filledEpochs and startTime decide whether it is active, upcoming or spent.
func writeStream(t *testing.T, a *app.App, ctx sdk.Context, streamID, filledEpochs uint64, startTime time.Time) streamertypes.Stream {
	t.Helper()

	coins := sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 3000))
	require.NoError(t, bankutil.FundModuleAccount(ctx, a.BankKeeper, streamertypes.ModuleName, coins))

	distr, err := streamertypes.NewDistrInfo([]streamertypes.DistrRecord{{GaugeId: 1, Weight: math.NewInt(100)}})
	require.NoError(t, err)

	stream := streamertypes.NewStream(streamID, distr, coins, startTime, "day", streamEpochs, false, nil)
	stream.FilledEpochs = filledEpochs

	require.NoError(t, a.StreamerKeeper.SetStreamWithRefKey(ctx, &stream))
	a.StreamerKeeper.SetLastStreamID(ctx, streamID)

	return stream
}

// writeRunningStream stores the stream the unwind has to stop: started, with every epoch still to pay.
func writeRunningStream(t *testing.T, a *app.App, ctx sdk.Context) streamertypes.Stream {
	t.Helper()
	return writeStream(t, a, ctx, app.PoolStreamID, 0, ctx.BlockTime().Add(-time.Minute))
}

func streamerBalance(a *app.App, ctx sdk.Context) sdk.Coins {
	return a.BankKeeper.GetAllBalances(ctx, a.AccountKeeper.GetModuleAddress(streamertypes.ModuleName))
}

// runStreamerBlocks drives the two paths which would pay a stream out: the streamer's own end block and the day
// epoch hooks, which every begin block walks one step of.
func runStreamerBlocks(t *testing.T, a *app.App, ctx sdk.Context) {
	t.Helper()

	for h := int64(2); h <= 4; h++ {
		blockCtx := ctx.WithBlockHeight(h).WithBlockTime(ctx.BlockTime().Add(time.Duration(h) * time.Hour))
		require.NotPanics(t, func() {
			_, err := a.BeginBlocker(blockCtx)
			require.NoError(t, err)
			_, err = a.EndBlocker(blockCtx)
			require.NoError(t, err)
		}, "height %d", h)
	}
}

// A stream which has started and still has epochs to pay is what the stop is for.
func TestStopStreamEndsARunningStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	writeRunningStream(t, a, ctx)
	require.Len(t, a.StreamerKeeper.GetActiveStreams(ctx), 1)
	balanceBefore := streamerBalance(a, ctx)

	require.NoError(t, app.StopStream(&a.AppKeepers, ctx, app.PoolStreamID))

	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	finished := a.StreamerKeeper.GetFinishedStreams(ctx)
	require.Len(t, finished, 1)
	require.Equal(t, app.PoolStreamID, finished[0].Id)
	require.True(t, finished[0].DistributedCoins.IsZero(), "stopping must not pay the gauge out")

	runStreamerBlocks(t, a, ctx)

	require.Equal(t, balanceBefore, streamerBalance(a, ctx), "the undistributed coins stay in the module account")
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.True(t, a.StreamerKeeper.GetFinishedStreams(ctx)[0].DistributedCoins.IsZero())
}

// A stream whose start time has not come yet is filed under a different reference list, and stopping it has to
// remove it from that one.
func TestStopStreamEndsAnUpcomingStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	writeStream(t, a, ctx, app.PoolStreamID, 0, ctx.BlockTime().Add(time.Hour))
	require.Len(t, a.StreamerKeeper.GetUpcomingStreams(ctx), 1)

	require.NoError(t, app.StopStream(&a.AppKeepers, ctx, app.PoolStreamID))

	require.Empty(t, a.StreamerKeeper.GetUpcomingStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// A stream is taken off the list it is really filed under, not the one its own state reports. Nothing moves an
// upcoming stream to the active list before its start time has passed, so a stream whose start time went by in a
// block the streamer did not run in is still filed as upcoming while calling itself active.
func TestStopStreamEndsAStreamFiledAsUpcomingAfterItsStartTime(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	stream := writeStream(t, a, ctx, app.PoolStreamID, 0, ctx.BlockTime().Add(time.Hour))
	require.Len(t, a.StreamerKeeper.GetUpcomingStreams(ctx), 1)

	started := ctx.WithBlockTime(stream.StartTime.Add(time.Hour))
	require.True(t, stream.IsActiveStream(started.BlockTime()), "the stream calls itself active")
	require.Error(t, a.StreamerKeeper.TerminateStream(started, app.PoolStreamID),
		"terminating by the stream's own state is what the stop has to avoid")

	require.NoError(t, app.StopStream(&a.AppKeepers, started, app.PoolStreamID))

	require.Empty(t, a.StreamerKeeper.GetUpcomingStreams(ctx))
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
	require.Len(t, a.StreamerKeeper.GetFinishedStreams(ctx), 1)
}

// A stream which has paid all of its epochs is already off the active list. There is nothing left to stop, and the
// activation must not report that as a failure.
func TestStopStreamIgnoresASpentStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	writeStream(t, a, ctx, app.PoolStreamID, streamEpochs, ctx.BlockTime().Add(-time.Minute))
	before := a.StreamerKeeper.GetFinishedStreams(ctx)
	require.Len(t, before, 1)

	require.NoError(t, app.StopStream(&a.AppKeepers, ctx, app.PoolStreamID))

	require.Equal(t, before, a.StreamerKeeper.GetFinishedStreams(ctx))
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
}

// The case the stream's own state cannot report: governance terminated the stream before the activation height.
// TerminateStream moved it to the finished list but left FilledEpochs alone, so it still looks active to itself and
// a second terminate errors on the active reference which is no longer there.
func TestStopStreamIgnoresAStreamGovernanceAlreadyStopped(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	writeRunningStream(t, a, ctx)
	require.NoError(t, a.StreamerKeeper.TerminateStream(ctx, app.PoolStreamID))

	stream, err := a.StreamerKeeper.GetStreamByID(ctx, app.PoolStreamID)
	require.NoError(t, err)
	require.True(t, stream.IsActiveStream(ctx.BlockTime()), "the stream still looks active to itself")
	require.False(t, stream.IsFinishedStream(ctx.BlockTime()))
	require.Error(t, a.StreamerKeeper.TerminateStream(ctx, app.PoolStreamID),
		"a second terminate is what the stop has to avoid")

	before := a.StreamerKeeper.GetFinishedStreams(ctx)

	require.NoError(t, app.StopStream(&a.AppKeepers, ctx, app.PoolStreamID))

	require.Equal(t, before, a.StreamerKeeper.GetFinishedStreams(ctx))
	require.Empty(t, a.StreamerKeeper.GetActiveStreams(ctx))
}

// A stream id which names nothing is not a state the stop can make sense of, so it reports it.
func TestStopStreamReportsAMissingStream(t *testing.T) {
	a := apptesting.Setup(t)
	ctx := unwindCtx(a, apptesting.TestChainID)

	require.ErrorContains(t, app.StopStream(&a.AppKeepers, ctx, app.PoolStreamID), "does not exist")
}

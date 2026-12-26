package keeper_test

import (
	"encoding/json"
	"errors"
	"fmt"
	stdmath "math"
	"math/rand"
	"strings"
	"testing"

	"cosmossdk.io/math"
	"cosmossdk.io/store/rootmulti"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	cdctypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/testutil/testdata"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/osmosis-labs/osmosis/osmomath"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
	"github.com/dymensionxyz/dymension/v3/x/agent"
	"github.com/dymensionxyz/dymension/v3/x/agent/keeper"
	"github.com/dymensionxyz/dymension/v3/x/agent/types"
	"github.com/dymensionxyz/dymension/v3/x/common/tee"
)

// setupReputation seeds an agent with an owner and action history under params
// with a zero feedback fee (bankKeeper is nil in the unit setup; fee charging
// is covered by ReputationFeeTestSuite).
func setupReputation(t *testing.T) (sdk.Context, *keeper.Keeper, types.MsgServer, string) {
	t.Helper()
	ctx, k, _ := setup(t)
	params := types.DefaultParams()
	params.FeedbackFee = sdk.NewCoin(params.FeedbackFee.Denom, math.ZeroInt())
	require.NoError(t, k.SetParams(ctx, params))
	own := owner(t)
	require.NoError(t, k.SetAgent(ctx, types.Agent{
		Id:        "agent1",
		Owner:     own,
		Policy:    tee.Policy{},
		Active:    true,
		ActionSeq: 3,
	}))
	return ctx, k, keeper.NewMsgServerImpl(*k), own
}

func client(t *testing.T) string {
	t.Helper()
	_, _, addr := testdata.KeyTestPubAddr()
	return addr.String()
}

// undecayedReputation is agent1's aggregate when the weighted sums equal the
// lifetime totals.
func undecayedReputation(count, scoreSum, height int64) types.Reputation {
	return types.Reputation{
		AgentId:          "agent1",
		Count:            uint64(count),    //nolint:gosec
		ScoreSum:         uint64(scoreSum), //nolint:gosec
		WeightedScoreSum: osmomath.NewBigDec(scoreSum),
		WeightSum:        osmomath.NewBigDec(count),
		LastDecayHeight:  height,
	}
}

func setRetention(t *testing.T, ctx sdk.Context, k *keeper.Keeper, retention string) {
	t.Helper()
	params, err := k.GetParams(ctx)
	require.NoError(t, err)
	params.ReputationRetentionPerBlock = math.LegacyMustNewDecFromStr(retention)
	require.NoError(t, params.Validate())
	require.NoError(t, k.SetParams(ctx, params))
}

func queryReputation(t *testing.T, ctx sdk.Context, k *keeper.Keeper) *types.QueryAgentReputationResponse {
	t.Helper()
	res, err := k.AgentReputation(ctx, &types.QueryAgentReputationRequest{AgentId: "agent1"})
	require.NoError(t, err)
	return res
}

type rating struct {
	score  uint32
	height int64
}

// requireClosedForm checks the query at ctx's height against
// sum(l^age * score) / sum(l^age), computed independently in floating point.
func requireClosedForm(t *testing.T, ctx sdk.Context, k *keeper.Keeper, retention float64, ratings ...rating) {
	t.Helper()
	var scoreSum, weightSum float64
	for _, r := range ratings {
		w := stdmath.Pow(retention, float64(ctx.BlockHeight()-r.height))
		scoreSum += w * float64(r.score)
		weightSum += w
	}
	res := queryReputation(t, ctx, k)
	require.InDelta(t, scoreSum/weightSum, float64(res.DecayedAverageScore), 1)
	require.InDelta(t, weightSum, math.LegacyMustNewDecFromStr(res.RecencyWeight).MustFloat64(), 1e-9)
	require.False(t, res.RecencyStale)
}

func feedbackMsg(cl string, score uint32) *types.MsgSubmitFeedback {
	return types.NewMsgSubmitFeedback(cl, "agent1", score, "liveness", "", 0)
}

func TestSubmitFeedback_First(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	cl := client(t)

	_, err := ms.SubmitFeedback(ctx, types.NewMsgSubmitFeedback(cl, "agent1", 9000, "liveness", "quality", 2))
	require.NoError(t, err)

	fb, found := k.GetFeedback(ctx, "agent1", cl)
	require.True(t, found)
	require.Equal(t, uint32(9000), fb.Score)
	require.Equal(t, "liveness", fb.Tag1)
	require.Equal(t, "quality", fb.Tag2)
	require.Equal(t, uint64(2), fb.EvidenceSeq)
	require.Equal(t, int64(10), fb.Height)

	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, undecayedReputation(1, 9000, 10), rep)

	res, err := k.AgentReputation(ctx, &types.QueryAgentReputationRequest{AgentId: "agent1"})
	require.NoError(t, err)
	require.Equal(t, uint32(9000), res.AverageScore)
}

func TestSubmitFeedback_SecondClient(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)

	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 9000))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(ctx, feedbackMsg(client(t), 8000))
	require.NoError(t, err)

	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, uint64(2), rep.Count)
	require.Equal(t, uint64(17000), rep.ScoreSum)

	res, err := k.AgentReputation(ctx, &types.QueryAgentReputationRequest{AgentId: "agent1"})
	require.NoError(t, err)
	require.Equal(t, uint32(8500), res.AverageScore)
}

func TestSubmitFeedback_ResubmissionOverwrites(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	cl := client(t)

	_, err := ms.SubmitFeedback(ctx, types.NewMsgSubmitFeedback(cl, "agent1", 9000, "liveness", "", 0))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(ctx, types.NewMsgSubmitFeedback(cl, "agent1", 4000, "reliability", "quality", 1))
	require.NoError(t, err)

	fb, found := k.GetFeedback(ctx, "agent1", cl)
	require.True(t, found)
	require.Equal(t, uint32(4000), fb.Score)
	require.Equal(t, "reliability", fb.Tag1)
	require.Equal(t, "quality", fb.Tag2)
	require.Equal(t, uint64(1), fb.EvidenceSeq)

	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, undecayedReputation(1, 4000, 10), rep)
}

func TestRevokeFeedback(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	cl1 := client(t)
	cl2 := client(t)

	_, err := ms.SubmitFeedback(ctx, feedbackMsg(cl1, 9000))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(ctx, feedbackMsg(cl2, 7000))
	require.NoError(t, err)

	_, err = ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(cl1, "agent1"))
	require.NoError(t, err)

	_, found := k.GetFeedback(ctx, "agent1", cl1)
	require.False(t, found)
	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, undecayedReputation(1, 7000, 10), rep)

	// revoking the last feedback deletes the aggregate entirely
	_, err = ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(cl2, "agent1"))
	require.NoError(t, err)
	_, found = k.GetReputation(ctx, "agent1")
	require.False(t, found)

	res, err := k.AgentReputation(ctx, &types.QueryAgentReputationRequest{AgentId: "agent1"})
	require.NoError(t, err)
	require.Equal(t, types.Reputation{}, res.Reputation)
	require.Equal(t, uint32(0), res.AverageScore)
}

func TestRevokeFeedback_NotFound(t *testing.T) {
	ctx, _, ms, _ := setupReputation(t)

	_, err := ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(client(t), "agent1"))
	require.ErrorIs(t, err, types.ErrFeedbackNotFound)
}

func TestSubmitFeedback_Errors(t *testing.T) {
	ctx, k, ms, own := setupReputation(t)

	cases := []struct {
		name string
		msg  *types.MsgSubmitFeedback
		err  error
	}{
		{"score too high", types.NewMsgSubmitFeedback(client(t), "agent1", 10001, "liveness", "", 0), types.ErrInvalidScore},
		{"empty tag1", types.NewMsgSubmitFeedback(client(t), "agent1", 100, "", "", 0), types.ErrInvalidTag},
		{"control char tag", types.NewMsgSubmitFeedback(client(t), "agent1", 100, "live\nness", "", 0), types.ErrInvalidTag},
		{"oversized tag1", types.NewMsgSubmitFeedback(client(t), "agent1", 100, strings.Repeat("a", 33), "", 0), types.ErrInvalidTag},
		{"oversized tag2", types.NewMsgSubmitFeedback(client(t), "agent1", 100, "liveness", strings.Repeat("a", 33), 0), types.ErrInvalidTag},
		{"evidence at action seq", types.NewMsgSubmitFeedback(client(t), "agent1", 100, "liveness", "", 3), types.ErrInvalidEvidence},
		{"unknown agent", types.NewMsgSubmitFeedback(client(t), "ghost", 100, "liveness", "", 0), types.ErrAgentNotFound},
		{"self feedback", types.NewMsgSubmitFeedback(own, "agent1", 100, "liveness", "", 0), types.ErrSelfFeedback},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ms.SubmitFeedback(ctx, tc.msg)
			require.ErrorIs(t, err, tc.err)

			_, found := k.GetFeedback(ctx, tc.msg.AgentId, tc.msg.Client)
			require.False(t, found)
			_, found = k.GetReputation(ctx, tc.msg.AgentId)
			require.False(t, found)
		})
	}
}

func TestSubmitFeedback_ZeroActionHistory(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	require.NoError(t, k.SetAgent(ctx, types.Agent{Id: "fresh", Owner: owner(t), Active: true, ActionSeq: 0}))

	_, err := ms.SubmitFeedback(ctx, types.NewMsgSubmitFeedback(client(t), "fresh", 100, "liveness", "", 0))
	require.ErrorIs(t, err, types.ErrInvalidEvidence)
}

func TestAgentFeedbackQuery(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	cl := client(t)

	_, err := ms.SubmitFeedback(ctx, feedbackMsg(cl, 5000))
	require.NoError(t, err)

	res, err := k.AgentFeedback(ctx, &types.QueryAgentFeedbackRequest{AgentId: "agent1", Client: cl})
	require.NoError(t, err)
	require.Equal(t, uint32(5000), res.Feedback.Score)

	_, err = k.AgentFeedback(ctx, &types.QueryAgentFeedbackRequest{AgentId: "agent1", Client: client(t)})
	require.ErrorIs(t, err, types.ErrFeedbackNotFound)

	_, err = k.AgentFeedback(ctx, &types.QueryAgentFeedbackRequest{AgentId: "", Client: cl})
	require.True(t, errors.Is(err, gerrc.ErrInvalidArgument))
	_, err = k.AgentFeedback(ctx, &types.QueryAgentFeedbackRequest{AgentId: "agent1", Client: ""})
	require.True(t, errors.Is(err, gerrc.ErrInvalidArgument))
}

func TestAgentFeedbacksQueryScopedAndPaginated(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	require.NoError(t, k.SetAgent(ctx, types.Agent{Id: "agent2", Owner: owner(t), Active: true, ActionSeq: 1}))

	for i := 0; i < 3; i++ {
		_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), uint32(1000*(i+1)))) //nolint:gosec
		require.NoError(t, err)
	}
	_, err := ms.SubmitFeedback(ctx, types.NewMsgSubmitFeedback(client(t), "agent2", 100, "liveness", "", 0))
	require.NoError(t, err)

	all, err := k.AgentFeedbacks(ctx, &types.QueryAgentFeedbacksRequest{AgentId: "agent1"})
	require.NoError(t, err)
	require.Len(t, all.Feedbacks, 3)
	for _, f := range all.Feedbacks {
		require.Equal(t, "agent1", f.AgentId)
	}

	page, err := k.AgentFeedbacks(ctx, &types.QueryAgentFeedbacksRequest{
		AgentId:    "agent1",
		Pagination: &query.PageRequest{Limit: 2, CountTotal: true},
	})
	require.NoError(t, err)
	require.Len(t, page.Feedbacks, 2)
	require.NotNil(t, page.Pagination.NextKey)
	require.Equal(t, uint64(3), page.Pagination.Total)

	rest, err := k.AgentFeedbacks(ctx, &types.QueryAgentFeedbacksRequest{
		AgentId:    "agent1",
		Pagination: &query.PageRequest{Key: page.Pagination.NextKey},
	})
	require.NoError(t, err)
	require.Len(t, rest.Feedbacks, 1)

	_, err = k.AgentFeedbacks(ctx, &types.QueryAgentFeedbacksRequest{AgentId: ""})
	require.True(t, errors.Is(err, gerrc.ErrInvalidArgument))
}

func TestGenesisRoundTripWithFeedback(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)

	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 9000))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(ctx, feedbackMsg(client(t), 3000))
	require.NoError(t, err)

	exported := keeper.ExportGenesis(ctx, k)
	require.NoError(t, exported.Validate())
	require.Len(t, exported.Feedbacks, 2)

	ctx2, k2, _ := setup(t)
	keeper.InitGenesis(ctx2, k2, *exported)
	require.Equal(t, exported, keeper.ExportGenesis(ctx2, k2))

	// aggregates are recomputed from the imported feedback set
	rep, found := k2.GetReputation(ctx2, "agent1")
	require.True(t, found)
	require.Equal(t, undecayedReputation(2, 12000, 10), rep)
}

func TestReputationDecay_DisabledMatchesLifetimeMean(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	rng := rand.New(rand.NewSource(1)) //nolint:gosec
	clients := []string{client(t), client(t), client(t), client(t)}

	var submits, overwrites, revokes int
	for i := 0; i < 300; i++ {
		ctx = ctx.WithBlockHeight(ctx.BlockHeight() + rng.Int63n(1000))
		cl := clients[rng.Intn(len(clients))]
		_, had := k.GetFeedback(ctx, "agent1", cl)
		var err error
		switch {
		case had && rng.Intn(2) == 0:
			revokes++
			_, err = ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(cl, "agent1"))
		default:
			if had {
				overwrites++
			} else {
				submits++
			}
			_, err = ms.SubmitFeedback(ctx, feedbackMsg(cl, uint32(rng.Intn(types.MaxFeedbackScore+1)))) //nolint:gosec
		}
		require.NoError(t, err)

		rep, found := k.GetReputation(ctx, "agent1")
		if !found {
			continue
		}
		later := ctx.WithBlockHeight(ctx.BlockHeight() + 5_000_000)
		res := queryReputation(t, later, k)
		require.Equal(t, uint32(rep.ScoreSum/rep.Count), res.AverageScore) //nolint:gosec
		require.Equal(t, res.AverageScore, res.DecayedAverageScore)
		require.Equal(t, math.LegacyNewDec(int64(rep.Count)).String(), res.RecencyWeight) //nolint:gosec
		require.False(t, res.RecencyStale)
	}
	require.Positive(t, submits)
	require.Positive(t, overwrites)
	require.Positive(t, revokes)
}

// While decay is disabled the two averages are equal for any number of ratings,
// including a mean just below the next integer.
func TestReputationDecay_DisabledIsExactForLargeAggregate(t *testing.T) {
	ctx, k, _, _ := setupReputation(t)
	// 9,999,999 ratings of 10000 and one of 9999
	require.NoError(t, k.SetReputation(ctx, undecayedReputation(10_000_000, 99_999_999_999, ctx.BlockHeight())))

	later := ctx.WithBlockHeight(ctx.BlockHeight() + 1000)
	res := queryReputation(t, later, k)
	require.Equal(t, uint32(9999), res.AverageScore)
	require.Equal(t, uint32(9999), res.DecayedAverageScore)
	require.Equal(t, math.LegacyNewDec(10_000_000).String(), res.RecencyWeight)
	require.False(t, res.RecencyStale)

	decayed, raw, weight, stale, found := k.ReputationScore(later, "agent1")
	require.True(t, found)
	require.Equal(t, uint32(9999), raw)
	require.Equal(t, uint32(9999), decayed)
	require.Equal(t, math.LegacyNewDec(10_000_000), weight)
	require.False(t, stale)
}

func TestReputationDecay_ClosedForm(t *testing.T) {
	const retention = 0.999
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.999")
	at := func(h int64) sdk.Context { return ctx.WithBlockHeight(h) }
	a, b, c := client(t), client(t), client(t)

	submit := func(h int64, cl string, score uint32) {
		t.Helper()
		_, err := ms.SubmitFeedback(at(h), feedbackMsg(cl, score))
		require.NoError(t, err)
	}

	submit(100, a, 8000)
	submit(800, b, 8000)
	requireClosedForm(t, at(1500), k, retention, rating{8000, 100}, rating{8000, 800})

	submit(1500, c, 2000)
	requireClosedForm(t, at(1500), k, retention, rating{8000, 100}, rating{8000, 800}, rating{2000, 1500})
	requireClosedForm(t, at(4000), k, retention, rating{8000, 100}, rating{8000, 800}, rating{2000, 1500})

	// an overwrite replaces the old score and restarts its age
	submit(2500, a, 500)
	requireClosedForm(t, at(3000), k, retention, rating{500, 2500}, rating{8000, 800}, rating{2000, 1500})

	_, err := ms.RevokeFeedback(at(3200), types.NewMsgRevokeFeedback(c, "agent1"))
	require.NoError(t, err)
	requireClosedForm(t, at(3500), k, retention, rating{500, 2500}, rating{8000, 800})

	// lifetime mean is unaffected by age, and querying persists nothing
	require.Equal(t, uint32(4250), queryReputation(t, at(3500), k).AverageScore)
	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, int64(3200), rep.LastDecayHeight)
}

func TestReputationDecay_IdleAgentGoesStale(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.999")
	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), types.MaxFeedbackScore))
	require.NoError(t, err)
	after := func(gap int64) *types.QueryAgentReputationResponse {
		return queryReputation(t, ctx.WithBlockHeight(ctx.BlockHeight()+gap), k)
	}

	prev := math.LegacyNewDec(2)
	for _, gap := range []int64{0, 1000, 10_000, 30_000} {
		res := after(gap)
		w := math.LegacyMustNewDecFromStr(res.RecencyWeight)
		require.True(t, w.LT(prev) && w.IsPositive(), "gap %d weight %s", gap, w)
		require.False(t, res.RecencyStale)
		require.Equal(t, uint32(types.MaxFeedbackScore), res.AverageScore)
		prev = w
	}

	for _, gap := range []int64{100_000, 10_000_000, stdmath.MaxInt64 - ctx.BlockHeight()} {
		res := after(gap)
		require.True(t, res.RecencyStale)
		require.True(t, math.LegacyMustNewDecFromStr(res.RecencyWeight).IsZero())
		require.Zero(t, res.DecayedAverageScore)
		require.Equal(t, uint32(types.MaxFeedbackScore), res.AverageScore)
	}

	// fresh feedback revives a fully stale agent, dominated by the new score
	revived := ctx.WithBlockHeight(ctx.BlockHeight() + 10_000_000)
	_, err = ms.SubmitFeedback(revived, feedbackMsg(client(t), 3000))
	require.NoError(t, err)
	res := queryReputation(t, revived, k)
	require.Equal(t, uint32(3000), res.DecayedAverageScore)
	require.Equal(t, uint32(6500), res.AverageScore)
}

// The documented half-life recipe for enabling decay halves the weight after
// H = 1,000,000 blocks.
func TestReputationDecay_ReferenceHalfLife(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.999999306852819")
	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 9000))
	require.NoError(t, err)
	res := queryReputation(t, ctx.WithBlockHeight(ctx.BlockHeight()+1_000_000), k)
	require.InDelta(t, 0.5, math.LegacyMustNewDecFromStr(res.RecencyWeight).MustFloat64(), 1e-6)
	require.InDelta(t, 9000, float64(res.DecayedAverageScore), 1)
}

func TestReputationDecay_SumsNeverNegative(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	rng := rand.New(rand.NewSource(2)) //nolint:gosec
	// the permanent client keeps the aggregate alive across every revoke
	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 7000))
	require.NoError(t, err)
	clients := []string{client(t), client(t), client(t)}
	retentions := []string{"0.9", "0.999", "0.999999306852819", "0.5", "1"}

	var clamped int
	for i := 0; i < 500; i++ {
		// changing retention retroactively re-ages entries, so subtractions can
		// exceed what the sums hold
		setRetention(t, ctx, k, retentions[rng.Intn(len(retentions))])
		ctx = ctx.WithBlockHeight(ctx.BlockHeight() + rng.Int63n(50))
		cl := clients[rng.Intn(len(clients))]
		if _, had := k.GetFeedback(ctx, "agent1", cl); had && rng.Intn(2) == 0 {
			_, err = ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(cl, "agent1"))
		} else {
			_, err = ms.SubmitFeedback(ctx, feedbackMsg(cl, uint32(rng.Intn(types.MaxFeedbackScore+1)))) //nolint:gosec
		}
		require.NoError(t, err)

		rep, found := k.GetReputation(ctx, "agent1")
		require.True(t, found)
		require.False(t, rep.WeightSum.IsNegative())
		require.False(t, rep.WeightedScoreSum.IsNegative())
		if rep.WeightSum.IsZero() || rep.WeightedScoreSum.IsZero() {
			clamped++
		}
		require.LessOrEqual(t, queryReputation(t, ctx, k).DecayedAverageScore, uint32(types.MaxFeedbackScore))
	}
	require.Positive(t, clamped, "the run must exercise the clamp")
}

func TestReputationDecay_OverwriteThenRevoke(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.999")
	a, b := client(t), client(t)
	at := func(h int64) sdk.Context { return ctx.WithBlockHeight(h) }

	for _, step := range []struct {
		h     int64
		cl    string
		score uint32
	}{{100, a, 9000}, {200, b, 4000}, {700, a, 1000}} {
		_, err := ms.SubmitFeedback(at(step.h), feedbackMsg(step.cl, step.score))
		require.NoError(t, err)
	}
	_, err := ms.RevokeFeedback(at(1200), types.NewMsgRevokeFeedback(a, "agent1"))
	require.NoError(t, err)

	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.False(t, rep.WeightSum.IsNegative())
	require.False(t, rep.WeightedScoreSum.IsNegative())
	requireClosedForm(t, at(1200), k, 0.999, rating{4000, 200})
}

// Enabling decay ages the aggregate from its last write while disabled. With
// several clients that is the newest feedback's height, so older ratings are
// under-aged: the accepted drift across a retention change. It fades as new
// feedback arrives.
func TestReputationDecay_EnableWithSeveralClients(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	at := func(h int64) sdk.Context { return ctx.WithBlockHeight(h) }
	_, err := ms.SubmitFeedback(at(1), feedbackMsg(client(t), 10000))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(at(100), feedbackMsg(client(t), 0))
	require.NoError(t, err)

	setRetention(t, ctx, k, "0.5")
	// aging each rating from its own height would give ~0
	requireClosedForm(t, at(101), k, 0.5, rating{10000, 100}, rating{0, 100})
	require.Equal(t, uint32(5000), queryReputation(t, at(101), k).DecayedAverageScore)

	_, err = ms.SubmitFeedback(at(120), feedbackMsg(client(t), 0))
	require.NoError(t, err)
	require.Zero(t, queryReputation(t, at(120), k).DecayedAverageScore)
}

// A lone rating given while decay is disabled starts aging from when it was
// given, not from genesis or the upgrade, once decay is enabled.
func TestReputationDecay_EnableAndDisable(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	ctx = ctx.WithBlockHeight(1_000_000)
	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 9000))
	require.NoError(t, err)

	setRetention(t, ctx, k, "0.999")
	requireClosedForm(t, ctx.WithBlockHeight(1_000_500), k, 0.999, rating{9000, 1_000_000})

	ctx = ctx.WithBlockHeight(1_002_000)
	_, err = ms.SubmitFeedback(ctx, feedbackMsg(client(t), 2000))
	require.NoError(t, err)
	requireClosedForm(t, ctx, k, 0.999, rating{9000, 1_000_000}, rating{2000, 1_002_000})

	setRetention(t, ctx, k, "1")
	res := queryReputation(t, ctx, k)
	require.Equal(t, uint32(5500), res.AverageScore)
	require.Equal(t, uint32(5500), res.DecayedAverageScore)
}

func TestReputationScore(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	_, _, weight, stale, found := k.ReputationScore(ctx, "agent1")
	require.False(t, found)
	require.False(t, stale)
	require.True(t, weight.IsZero())

	setRetention(t, ctx, k, "0.5")
	_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), 8000))
	require.NoError(t, err)
	decayed, raw, weight, stale, found := k.ReputationScore(ctx.WithBlockHeight(ctx.BlockHeight()+2), "agent1")
	require.True(t, found)
	require.False(t, stale)
	require.Equal(t, uint32(8000), decayed)
	require.Equal(t, uint32(8000), raw)
	require.Equal(t, math.LegacyNewDecWithPrec(25, 2), weight)
}

func TestMigrate6to7_SeedsWeightedSums(t *testing.T) {
	ctx, k, _, _ := setupReputation(t)
	params, err := k.GetParams(ctx)
	require.NoError(t, err)
	params.ReputationRetentionPerBlock = math.LegacyDec{}
	require.NoError(t, k.SetParams(ctx, params))
	require.NoError(t, k.SetReputation(ctx, types.Reputation{AgentId: "agent1", Count: 3, ScoreSum: 20000}))
	require.NoError(t, k.SetReputation(ctx, types.Reputation{AgentId: "agent2", Count: 1, ScoreSum: 0}))

	const upgradeHeight = 5000
	ctx = ctx.WithBlockHeight(upgradeHeight)
	require.NoError(t, keeper.NewMigrator(*k).Migrate6to7(ctx))

	params, err = k.GetParams(ctx)
	require.NoError(t, err)
	require.NoError(t, params.Validate())
	require.Equal(t, math.LegacyOneDec(), params.ReputationRetentionPerBlock)

	rep, found := k.GetReputation(ctx, "agent1")
	require.True(t, found)
	require.Equal(t, undecayedReputation(3, 20000, upgradeHeight), rep)
	rep, found = k.GetReputation(ctx, "agent2")
	require.True(t, found)
	require.Equal(t, int64(upgradeHeight), rep.LastDecayHeight)

	res := queryReputation(t, ctx.WithBlockHeight(upgradeHeight+1000), k)
	require.Equal(t, uint32(6666), res.AverageScore)
	require.Equal(t, uint32(6666), res.DecayedAverageScore)
}

// Feedback keeps its age across an export at the same height coordinates and
// across a zero-height restart.
func TestGenesis_PreservesReputationDecay(t *testing.T) {
	const exportHeight = 3000
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.999")
	_, err := ms.SubmitFeedback(ctx.WithBlockHeight(100), feedbackMsg(client(t), 9000))
	require.NoError(t, err)
	_, err = ms.SubmitFeedback(ctx.WithBlockHeight(2000), feedbackMsg(client(t), 1000))
	require.NoError(t, err)
	ctx = ctx.WithBlockHeight(exportHeight)

	sameHeight, k2, _ := setup(t)
	sameHeight = sameHeight.WithBlockHeight(exportHeight)
	keeper.InitGenesis(sameHeight, k2, *keeper.ExportGenesis(ctx, k))
	requireClosedForm(t, sameHeight, k2, 0.999, rating{9000, 100}, rating{1000, 2000})

	require.NoError(t, k.RebaseFeedbackHeights(ctx, exportHeight))
	restarted, k3, _ := setup(t)
	restarted = restarted.WithBlockHeight(0)
	keeper.InitGenesis(restarted, k3, *keeper.ExportGenesis(ctx, k))
	requireClosedForm(t, restarted.WithBlockHeight(500), k3, 0.999, rating{9000, 100 - exportHeight}, rating{1000, 2000 - exportHeight})
}

// Heights ahead of the importing chain (an export that was not rebased) count
// as given at import, consistently for every later operation.
func TestGenesis_FutureFeedbackHeight(t *testing.T) {
	const retention, importHeight = 0.5, 10
	a, b := client(t), client(t)
	load := func(t *testing.T) (sdk.Context, *keeper.Keeper, types.MsgServer) {
		ctx, k, ms, own := setupReputation(t)
		g := types.DefaultGenesis()
		params, err := k.GetParams(ctx)
		require.NoError(t, err)
		g.Params = params
		g.Params.ReputationRetentionPerBlock = math.LegacyNewDecWithPrec(5, 1)
		g.Agents = []types.Agent{{Id: "agent1", Owner: own, Active: true, ActionSeq: 1}}
		for _, cl := range []string{a, b} {
			g.Feedbacks = append(g.Feedbacks, types.Feedback{AgentId: "agent1", Client: cl, Score: 9000, Tag1: "liveness", Height: importHeight + 100})
		}
		require.NoError(t, g.Validate())
		keeper.InitGenesis(ctx, k, *g)
		requireClosedForm(t, ctx, k, retention, rating{9000, importHeight}, rating{9000, importHeight})
		return ctx, k, ms
	}

	t.Run("revoke", func(t *testing.T) {
		ctx, k, ms := load(t)
		ctx = ctx.WithBlockHeight(importHeight + 1)
		_, err := ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(a, "agent1"))
		require.NoError(t, err)
		requireClosedForm(t, ctx, k, retention, rating{9000, importHeight})
	})
	t.Run("overwrite", func(t *testing.T) {
		ctx, k, ms := load(t)
		ctx = ctx.WithBlockHeight(importHeight + 1)
		_, err := ms.SubmitFeedback(ctx, feedbackMsg(a, 3000))
		require.NoError(t, err)
		requireClosedForm(t, ctx, k, retention, rating{3000, importHeight + 1}, rating{9000, importHeight})
	})
	t.Run("export and import", func(t *testing.T) {
		ctx, k, _ := load(t)
		ctx = ctx.WithBlockHeight(importHeight + 3)
		ctx2, k2, _ := setup(t)
		ctx2 = ctx2.WithBlockHeight(importHeight + 3)
		keeper.InitGenesis(ctx2, k2, *keeper.ExportGenesis(ctx, k))
		requireClosedForm(t, ctx2, k2, retention, rating{9000, importHeight}, rating{9000, importHeight})
	})
}

// requireScore checks that the public query, the keeper helper and a rebuild
// from exported genesis agree on the decayed average and staleness.
func requireScore(t *testing.T, ctx sdk.Context, k *keeper.Keeper, want uint32, stale bool) {
	t.Helper()
	rebuiltCtx, rebuilt, _ := setup(t)
	rebuiltCtx = rebuiltCtx.WithBlockHeight(ctx.BlockHeight())
	keeper.InitGenesis(rebuiltCtx, rebuilt, *keeper.ExportGenesis(ctx, k))

	for name, view := range map[string]struct {
		ctx sdk.Context
		k   *keeper.Keeper
	}{"live": {ctx, k}, "rebuilt": {rebuiltCtx, rebuilt}} {
		res := queryReputation(t, view.ctx, view.k)
		require.Equal(t, want, res.DecayedAverageScore, name)
		require.Equal(t, stale, res.RecencyStale, name)

		decayed, raw, weight, helperStale, found := view.k.ReputationScore(view.ctx, "agent1")
		require.True(t, found, name)
		require.Equal(t, res.DecayedAverageScore, decayed, name)
		require.Equal(t, res.AverageScore, raw, name)
		require.Equal(t, res.RecencyWeight, weight.String(), name)
		require.Equal(t, res.RecencyStale, helperStale, name)
	}
}

// A temporary rating given after a long gap must leave no trace once revoked:
// the older ratings keep their average for as long as their weight is nonzero.
func TestReputationDecay_TemporaryRatingLeavesNoTrace(t *testing.T) {
	const last = 101 // height of the newest surviving rating
	type env struct {
		ms      types.MsgServer
		k       *keeper.Keeper
		ctx     sdk.Context
		visitor string
	}
	submit := func(t *testing.T, e env, h int64, score uint32) {
		t.Helper()
		_, err := e.ms.SubmitFeedback(e.ctx.WithBlockHeight(h), feedbackMsg(e.visitor, score))
		require.NoError(t, err)
	}
	revoke := func(t *testing.T, e env, h int64) {
		t.Helper()
		_, err := e.ms.RevokeFeedback(e.ctx.WithBlockHeight(h), types.NewMsgRevokeFeedback(e.visitor, "agent1"))
		require.NoError(t, err)
	}
	visits := map[string]func(t *testing.T, e env, h int64){
		"none": func(*testing.T, env, int64) {},
		"submit then revoke": func(t *testing.T, e env, h int64) {
			submit(t, e, h, 2000)
			revoke(t, e, h)
		},
		"submit, overwrite, revoke": func(t *testing.T, e env, h int64) {
			submit(t, e, h, 2000)
			submit(t, e, h, 10000)
			revoke(t, e, h)
		},
		"overwrite an old rating, then revoke": func(t *testing.T, e env, h int64) {
			submit(t, e, last, 500)
			submit(t, e, h, 2000)
			revoke(t, e, h)
		},
		"submit early, revoke late": func(t *testing.T, e env, h int64) {
			submit(t, e, last, 2000)
			revoke(t, e, h)
		},
		"repeated": func(t *testing.T, e env, h int64) {
			for i := 0; i < 200; i++ {
				submit(t, e, h, uint32(i*50)) //nolint:gosec
				revoke(t, e, h)
			}
		},
	}
	for name, visit := range visits {
		for _, tc := range []struct {
			retention string
			first     uint32 // rated one block before second
			second    uint32
			want      uint32
			gap       int64
			stale     bool
		}{
			{"0.5", 8000, 8000, 8000, 60, false}, // weight 1.3e-18
			{"0.5", 8000, 8000, 0, 61, true},     // weight 6.5e-19
			{"0.5", 8000, 8000, 8000, 30, false},
			{"0.5", 9000, 3000, 5000, 60, false}, // (0.5*9000 + 3000) / 1.5
			{"0.5", 0, 9000, 6000, 60, false},
			// ~60 half-lives at the documented reference retention
			{"0.999999306852819", 8000, 8000, 8000, 60_000_000, false},
			{"0.999999306852819", 8000, 8000, 0, 62_000_000, true},
		} {
			t.Run(fmt.Sprintf("%s/%s/%d,%d/gap %d", name, tc.retention, tc.first, tc.second, tc.gap), func(t *testing.T) {
				ctx, k, ms, _ := setupReputation(t)
				setRetention(t, ctx, k, tc.retention)
				_, err := ms.SubmitFeedback(ctx.WithBlockHeight(last-1), feedbackMsg(client(t), tc.first))
				require.NoError(t, err)
				_, err = ms.SubmitFeedback(ctx.WithBlockHeight(last), feedbackMsg(client(t), tc.second))
				require.NoError(t, err)

				visit(t, env{ms, k, ctx, client(t)}, last+tc.gap)
				requireScore(t, ctx.WithBlockHeight(last+tc.gap), k, tc.want, tc.stale)
			})
		}
	}
}

// Random submits, overwrites and revokes with gaps up to the precision limit
// stay within a point of the closed form over the surviving ratings.
func TestReputationDecay_RandomSequenceMatchesClosedForm(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	setRetention(t, ctx, k, "0.5")
	rng := rand.New(rand.NewSource(3)) //nolint:gosec
	clients := []string{client(t), client(t), client(t), client(t), client(t)}
	live := map[string]rating{}

	var checked, depleted int
	for i := 0; i < 3000; i++ {
		if rng.Intn(3) == 0 {
			ctx = ctx.WithBlockHeight(ctx.BlockHeight() + rng.Int63n(60))
		}
		cl := clients[rng.Intn(len(clients))]
		if _, had := live[cl]; had && rng.Intn(2) == 0 {
			_, err := ms.RevokeFeedback(ctx, types.NewMsgRevokeFeedback(cl, "agent1"))
			require.NoError(t, err)
			delete(live, cl)
		} else {
			score := uint32(rng.Intn(types.MaxFeedbackScore + 1)) //nolint:gosec
			_, err := ms.SubmitFeedback(ctx, feedbackMsg(cl, score))
			require.NoError(t, err)
			live[cl] = rating{score, ctx.BlockHeight()}
		}

		var scoreSum, weightSum float64
		for _, r := range live {
			w := stdmath.Pow(0.5, float64(ctx.BlockHeight()-r.height))
			scoreSum += w * float64(r.score)
			weightSum += w
		}
		if weightSum < 1.001e-18 { // also covers no ratings left
			continue
		}
		res := queryReputation(t, ctx, k)
		require.False(t, res.RecencyStale, "step %d", i)
		require.InDelta(t, scoreSum/weightSum, float64(res.DecayedAverageScore), 1, "step %d", i)
		checked++
		if weightSum < 1e-9 {
			depleted++
		}
	}
	require.Greater(t, checked, 1000)
	require.Greater(t, depleted, 50, "the run must reach nearly depleted weights")
}

// v6Params is the wire encoding of the current defaults without the retention
// field, as stored before consensus version 7.
func v6Params(t *testing.T) []byte {
	t.Helper()
	params := types.DefaultParams()
	bz, err := params.Marshal()
	require.NoError(t, err)
	var out []byte
	for len(bz) > 0 {
		num, _, n := protowire.ConsumeField(bz)
		require.Positive(t, n)
		if num != 14 {
			out = append(out, bz[:n]...)
		}
		bz = bz[n:]
	}
	require.Less(t, len(out), params.Size())
	return out
}

// A node upgraded to version 7 still answers queries at retained heights from
// before the migration, where the new fields are absent from the store.
func TestAgentReputation_HistoricalV6State(t *testing.T) {
	ctx, k, _ := setup(t)
	cms, ok := ctx.MultiStore().(*rootmulti.Store)
	require.True(t, ok)
	kv, ok := cms.GetStoreByName(types.StoreKey).(storetypes.KVStore)
	require.True(t, ok)

	var rep []byte
	rep = protowire.AppendTag(rep, 1, protowire.BytesType)
	rep = protowire.AppendString(rep, "agent1")
	rep = protowire.AppendTag(rep, 2, protowire.VarintType)
	rep = protowire.AppendVarint(rep, 3)
	rep = protowire.AppendTag(rep, 3, protowire.VarintType)
	rep = protowire.AppendVarint(rep, 20000)
	paramsKey, repKey := types.KeyParams, append(append([]byte{}, types.KeyReputation...), "agent1"...)
	kv.Set(paramsKey, v6Params(t))
	kv.Set(repKey, rep)
	v6 := cms.Commit().Version

	require.NoError(t, keeper.NewMigrator(*k).Migrate6to7(ctx))
	cms.Commit()

	old, err := cms.CacheMultiStoreWithVersion(v6)
	require.NoError(t, err)
	hist := ctx.WithMultiStore(old)
	res := queryReputation(t, hist, k)
	require.Equal(t, uint32(6666), res.AverageScore)
	require.Equal(t, uint32(6666), res.DecayedAverageScore)
	require.Equal(t, math.LegacyNewDec(3).String(), res.RecencyWeight)
	require.False(t, res.RecencyStale)
	require.Equal(t, undecayedReputation(3, 20000, ctx.BlockHeight()), res.Reputation)
	_, err = k.Params(hist, &types.QueryParamsRequest{})
	require.NoError(t, err)

	oldKV := old.GetKVStore(cms.StoreKeysByName()[types.StoreKey])
	require.Equal(t, rep, oldKV.Get(repKey), "reads must not write")
	require.Equal(t, v6Params(t), oldKV.Get(paramsKey), "reads must not write")
	require.Equal(t, uint32(6666), queryReputation(t, ctx, k).DecayedAverageScore)
}

func TestGenesis_V6ExportImports(t *testing.T) {
	ctx, k, ms, _ := setupReputation(t)
	for _, score := range []uint32{9000, 4000} {
		_, err := ms.SubmitFeedback(ctx, feedbackMsg(client(t), score))
		require.NoError(t, err)
	}
	cdc := codec.NewProtoCodec(cdctypes.NewInterfaceRegistry())
	withRetention := func(retention any) json.RawMessage {
		var g map[string]any
		require.NoError(t, json.Unmarshal(cdc.MustMarshalJSON(keeper.ExportGenesis(ctx, k)), &g))
		params, ok := g["params"].(map[string]any)
		require.True(t, ok)
		require.Contains(t, params, "reputation_retention_per_block")
		if retention == nil {
			delete(params, "reputation_retention_per_block")
		} else {
			params["reputation_retention_per_block"] = retention
		}
		bz, err := json.Marshal(g)
		require.NoError(t, err)
		return bz
	}

	ctx2, k2, _ := setup(t)
	module := agent.NewAppModule(cdc, k2)
	require.NoError(t, module.ValidateGenesis(cdc, nil, withRetention(nil)))
	for _, bad := range []string{"0", "-0.1", "1.1"} {
		require.ErrorContains(t, module.ValidateGenesis(cdc, nil, withRetention(bad)), "reputation retention")
	}

	module.InitGenesis(ctx2, cdc, withRetention(nil))
	params, err := k2.GetParams(ctx2)
	require.NoError(t, err)
	require.Equal(t, math.LegacyOneDec(), params.ReputationRetentionPerBlock)
	res := queryReputation(t, ctx2.WithBlockHeight(5000), k2)
	require.Equal(t, uint32(6500), res.AverageScore)
	require.Equal(t, uint32(6500), res.DecayedAverageScore)
}

func TestGenesisValidate_Feedbacks(t *testing.T) {
	fb := func(agentID, cl string, score uint32) types.Feedback {
		return types.Feedback{AgentId: agentID, Client: cl, Score: score, Tag1: "liveness"}
	}

	g := types.GenesisState{
		Params:    types.DefaultParams(),
		Feedbacks: []types.Feedback{fb("a1", "c1", 100), fb("a1", "c1", 200)},
	}
	require.ErrorContains(t, g.Validate(), "duplicate feedback")

	g = types.GenesisState{
		Params:    types.DefaultParams(),
		Feedbacks: []types.Feedback{fb("a1", "c1", 10001)},
	}
	require.ErrorContains(t, g.Validate(), "exceeds max")

	g = types.GenesisState{
		Params:    types.DefaultParams(),
		Feedbacks: []types.Feedback{fb("a1", "c1", 100), fb("a1", "c2", 100), fb("a2", "c1", 100)},
	}
	require.NoError(t, g.Validate())
}

// ReputationFeeTestSuite covers the bank interactions (fee charge + burn),
// which need the full app.
type ReputationFeeTestSuite struct {
	apptesting.KeeperTestHelper

	msgServer types.MsgServer
}

func TestReputationFeeTestSuite(t *testing.T) {
	suite.Run(t, new(ReputationFeeTestSuite))
}

func (s *ReputationFeeTestSuite) SetupTest() {
	app := apptesting.Setup(s.T())
	s.App = app
	s.Ctx = app.NewContext(false)
	s.msgServer = keeper.NewMsgServerImpl(*s.App.AgentKeeper)
}

func (s *ReputationFeeTestSuite) TestSubmitFeedback_FeeBurned() {
	k := s.App.AgentKeeper
	params, err := k.GetParams(s.Ctx)
	s.Require().NoError(err)
	fee := params.FeedbackFee
	s.Require().False(fee.IsZero())

	_, _, own := testdata.KeyTestPubAddr()
	s.Require().NoError(k.SetAgent(s.Ctx, types.Agent{Id: "agent1", Owner: own.String(), Active: true, ActionSeq: 1}))

	_, _, cl := testdata.KeyTestPubAddr()
	s.FundAcc(cl, sdk.NewCoins(sdk.NewCoin(fee.Denom, fee.Amount.MulRaw(10))))
	balBefore := s.App.BankKeeper.GetBalance(s.Ctx, cl, fee.Denom)
	supplyBefore := s.App.BankKeeper.GetSupply(s.Ctx, fee.Denom)

	_, err = s.msgServer.SubmitFeedback(s.Ctx, types.NewMsgSubmitFeedback(cl.String(), "agent1", 9000, "liveness", "", 0))
	s.Require().NoError(err)

	balAfter := s.App.BankKeeper.GetBalance(s.Ctx, cl, fee.Denom)
	s.Require().Equal(balBefore.Amount.Sub(fee.Amount), balAfter.Amount)
	supplyAfter := s.App.BankKeeper.GetSupply(s.Ctx, fee.Denom)
	s.Require().Equal(supplyBefore.Amount.Sub(fee.Amount), supplyAfter.Amount)

	// revoke charges nothing
	balBeforeRevoke := s.App.BankKeeper.GetBalance(s.Ctx, cl, fee.Denom)
	_, err = s.msgServer.RevokeFeedback(s.Ctx, types.NewMsgRevokeFeedback(cl.String(), "agent1"))
	s.Require().NoError(err)
	s.Require().Equal(balBeforeRevoke, s.App.BankKeeper.GetBalance(s.Ctx, cl, fee.Denom))
}

func (s *ReputationFeeTestSuite) TestSubmitFeedback_InsufficientFee() {
	k := s.App.AgentKeeper
	_, _, own := testdata.KeyTestPubAddr()
	s.Require().NoError(k.SetAgent(s.Ctx, types.Agent{Id: "agent1", Owner: own.String(), Active: true, ActionSeq: 1}))

	_, _, cl := testdata.KeyTestPubAddr()
	_, err := s.msgServer.SubmitFeedback(s.Ctx, types.NewMsgSubmitFeedback(cl.String(), "agent1", 9000, "liveness", "", 0))
	s.Require().ErrorIs(err, types.ErrFeedbackFeePayment)

	_, found := k.GetFeedback(s.Ctx, "agent1", cl.String())
	s.Require().False(found)
}

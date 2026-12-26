package keeper

import (
	"errors"
	"math/big"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/osmosis-labs/osmosis/osmomath"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

func (k Keeper) SetFeedback(ctx sdk.Context, fb types.Feedback) error {
	return k.feedback.Set(ctx, collections.Join(fb.AgentId, fb.Client), fb)
}

// GetFeedback returns the feedback for (agentID, client) and whether it was
// found.
func (k Keeper) GetFeedback(ctx sdk.Context, agentID, client string) (types.Feedback, bool) {
	fb, err := k.feedback.Get(ctx, collections.Join(agentID, client))
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return types.Feedback{}, false
		}
		panic(err)
	}
	return fb, true
}

// newReputation returns an empty aggregate for agentID as of height h.
func newReputation(agentID string, h int64) types.Reputation {
	rep := types.Reputation{AgentId: agentID}
	setUndecayed(&rep, h)
	return rep
}

func (k Keeper) SetReputation(ctx sdk.Context, rep types.Reputation) error {
	return k.reputation.Set(ctx, rep.AgentId, rep)
}

// GetReputation returns the reputation aggregate for agentID and whether it
// was found.
func (k Keeper) GetReputation(ctx sdk.Context, agentID string) (types.Reputation, bool) {
	rep, err := k.reputation.Get(ctx, agentID)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return types.Reputation{}, false
		}
		panic(err)
	}
	if rep.WeightSum.IsNil() {
		// historical state older than consensus version 7
		setUndecayed(&rep, ctx.BlockHeight())
	}
	return rep, true
}

// ReputationScore returns the agent's recency-weighted and lifetime average
// scores (both 0..MaxFeedbackScore) at the current height, without persisting
// the decay. stale means all feedback has fully decayed: decayedScore is then
// 0 and rawScore is still the lifetime mean.
func (k Keeper) ReputationScore(ctx sdk.Context, agentID string) (decayedScore, rawScore uint32, recencyWeight math.LegacyDec, stale, found bool) {
	rep, found := k.GetReputation(ctx, agentID)
	if !found {
		return 0, 0, math.LegacyZeroDec(), false, false
	}
	params, err := k.GetParams(ctx)
	if err != nil {
		panic(err)
	}
	// average fits uint32: every score is <= MaxFeedbackScore, so the mean is too.
	rawScore = uint32(rep.ScoreSum / rep.Count) //nolint:gosec
	rollForward(&rep, ctx.BlockHeight(), params.ReputationRetentionPerBlock)
	recencyWeight = rep.WeightSum.SDKDec()
	if recencyWeight.IsZero() {
		return 0, rawScore, recencyWeight, true, true
	}
	if params.ReputationRetentionPerBlock.Equal(math.LegacyOneDec()) {
		return rawScore, rawScore, recencyWeight, false, true
	}
	return decayedAverage(rep), rawScore, recencyWeight, false, true
}

// RebaseFeedbackHeights re-expresses every feedback height relative to height
// for a zero-height export, so feedback keeps its age on the restarted chain.
func (k Keeper) RebaseFeedbackHeights(ctx sdk.Context, height int64) error {
	iter, err := k.feedback.Iterate(ctx, nil)
	if err != nil {
		return err
	}
	feedbacks, err := iter.Values()
	if err != nil {
		return err
	}
	for _, fb := range feedbacks {
		fb.Height -= height
		if err := k.SetFeedback(ctx, fb); err != nil {
			return err
		}
	}
	return nil
}

// decayWeight is the weight at height h of a unit entered at height from <= h.
func decayWeight(retention math.LegacyDec, from, h int64) osmomath.BigDec {
	return osmomath.BigDecFromSDKDec(retention).PowerInteger(uint64(h - from)) //nolint:gosec // no entry or aggregate is ahead of the chain
}

// rollForward decays the weighted sums to height h.
//
// The sums carry 36 decimals while feedback counts as fresh down to a weight of
// 1e-18, so the older ratings' average survives any later submit, overwrite or
// revoke for as long as they have a reportable weight.
func rollForward(rep *types.Reputation, h int64, retention math.LegacyDec) {
	if retention.Equal(math.LegacyOneDec()) {
		// Tracking the lifetime totals while decay is disabled keeps the two
		// averages equal even after decay was on, and keeps last_decay_height
		// current so enabling decay later does not age fresh feedback. The flip
		// side is that enabling decay ages the whole aggregate from its last write
		// while disabled, not each feedback from its own height.
		setUndecayed(rep, h)
		return
	}
	f := decayWeight(retention, rep.LastDecayHeight, h)
	rep.WeightedScoreSum = rep.WeightedScoreSum.Mul(f)
	rep.WeightSum = rep.WeightSum.Mul(f)
	rep.LastDecayHeight = h
}

// setUndecayed sets the weighted sums to the lifetime totals.
func setUndecayed(rep *types.Reputation, h int64) {
	rep.WeightedScoreSum = osmomath.NewDecFromBigInt(new(big.Int).SetUint64(rep.ScoreSum))
	rep.WeightSum = osmomath.NewDecFromBigInt(new(big.Int).SetUint64(rep.Count))
	rep.LastDecayHeight = h
}

func addDecayed(rep *types.Reputation, score uint32, weight osmomath.BigDec) {
	rep.WeightedScoreSum = rep.WeightedScoreSum.Add(weight.MulInt64(int64(score)))
	rep.WeightSum = rep.WeightSum.Add(weight)
}

// subDecayed removes old's contribution as of the height the sums are at.
// Rounding, or a retention change since old was submitted, can make that
// contribution exceed what the sums still hold, hence the clamp.
func subDecayed(rep *types.Reputation, old types.Feedback, retention math.LegacyDec) {
	w := decayWeight(retention, old.Height, rep.LastDecayHeight)
	zero := osmomath.ZeroDec()
	rep.WeightedScoreSum = osmomath.MaxDec(rep.WeightedScoreSum.Sub(w.MulInt64(int64(old.Score))), zero)
	rep.WeightSum = osmomath.MaxDec(rep.WeightSum.Sub(w), zero)
}

// averageTolerance absorbs the sums' rounding before the average is floored, so
// equal scores of 8000 do not read as 7999.
var averageTolerance = osmomath.NewDecWithPrec(1, 7)

// decayedAverage returns the average score of an aggregate with nonzero weight
// while decay is enabled.
// It caps at MaxFeedbackScore because after a retention change the two sums can
// clamp independently, so their ratio can exceed every individual score.
func decayedAverage(rep types.Reputation) uint32 {
	avg := rep.WeightedScoreSum.Quo(rep.WeightSum).Add(averageTolerance)
	return uint32(osmomath.MinDec(avg, osmomath.NewBigDec(types.MaxFeedbackScore)).TruncateInt64()) //nolint:gosec // within 0..MaxFeedbackScore
}

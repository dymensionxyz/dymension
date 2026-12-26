package keeper

import (
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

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
	decayedScore, recencyWeight = decayedView(rep, ctx.BlockHeight(), params.ReputationRetentionPerBlock)
	return decayedScore, rawScore, recencyWeight, recencyWeight.IsZero(), true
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
func decayWeight(retention math.LegacyDec, from, h int64) math.LegacyDec {
	return retention.Power(uint64(h - from)) //nolint:gosec // no entry or aggregate is ahead of the chain
}

// resetIfDisabled makes the weighted sums track the lifetime totals while decay
// is disabled. The two averages then agree even after decay was on, and
// last_decay_height stays current so enabling decay later does not age fresh
// feedback. The flip side is that enabling decay ages the whole aggregate from
// its last write while disabled, not each feedback from its own height.
func resetIfDisabled(rep *types.Reputation, h int64, retention math.LegacyDec) {
	if retention.Equal(math.LegacyOneDec()) {
		setUndecayed(rep, h)
	}
}

// rollForward decays the weighted sums to height h.
func rollForward(rep *types.Reputation, h int64, retention math.LegacyDec) {
	resetIfDisabled(rep, h, retention)
	if rep.LastDecayHeight == h {
		return
	}
	f := decayWeight(retention, rep.LastDecayHeight, h)
	rep.WeightedScoreSum = rep.WeightedScoreSum.Mul(f)
	rep.WeightSum = rep.WeightSum.Mul(f)
	rep.LastDecayHeight = h
}

// setUndecayed sets the weighted sums to the lifetime totals.
func setUndecayed(rep *types.Reputation, h int64) {
	rep.WeightedScoreSum = math.LegacyNewDecFromInt(math.NewIntFromUint64(rep.ScoreSum))
	rep.WeightSum = math.LegacyNewDecFromInt(math.NewIntFromUint64(rep.Count))
	rep.LastDecayHeight = h
}

func addDecayed(rep *types.Reputation, score uint32, weight math.LegacyDec) {
	rep.WeightedScoreSum = rep.WeightedScoreSum.Add(weight.MulInt64(int64(score)))
	rep.WeightSum = rep.WeightSum.Add(weight)
}

// subDecayed removes old's contribution as of the height the sums are at.
// Rounding, or a retention change since old was submitted, can make that
// contribution exceed what the sums still hold, hence the clamp.
func subDecayed(rep *types.Reputation, old types.Feedback, retention math.LegacyDec) {
	w := decayWeight(retention, old.Height, rep.LastDecayHeight)
	zero := math.LegacyZeroDec()
	rep.WeightedScoreSum = math.LegacyMaxDec(rep.WeightedScoreSum.Sub(w.MulInt64(int64(old.Score))), zero)
	rep.WeightSum = math.LegacyMaxDec(rep.WeightSum.Sub(w), zero)
}

// decayedView returns the decayed average and weight at height h. The common
// decay factor cancels out of the average, so it is taken from the undecayed
// sums: once the weight nears the decimal precision, rounding the two sums
// separately would distort their ratio.
func decayedView(rep types.Reputation, h int64, retention math.LegacyDec) (uint32, math.LegacyDec) {
	resetIfDisabled(&rep, h, retention)
	avg := decayedAverage(rep)
	rollForward(&rep, h, retention)
	if rep.WeightSum.IsZero() {
		avg = 0
	}
	return avg, rep.WeightSum
}

// decayedAverage caps at MaxFeedbackScore because the two sums round and clamp
// independently, so their ratio can exceed every individual score.
func decayedAverage(rep types.Reputation) uint32 {
	if rep.WeightSum.IsZero() {
		return 0
	}
	avg := rep.WeightedScoreSum.QuoTruncate(rep.WeightSum)
	return uint32(math.LegacyMinDec(avg, math.LegacyNewDec(types.MaxFeedbackScore)).TruncateInt64()) //nolint:gosec // within 0..MaxFeedbackScore
}

package keeper

import (
	"math/big"
	"math/rand"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

// maxFactor is 2^128 - 1: the largest value whose square math.Int.Mul still accepts.
var maxFactor = math.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)))

// the original expression is a chain of truncating divisions, which composes into a single floor, so the
// arbitrary precision version must agree with it on every input the original can handle
func oldLockRewardAmt(lockedAmt, coinAmount, lockSum math.Int, remainEpochs int64) math.Int {
	return lockedAmt.Mul(coinAmount).ToLegacyDec().QuoInt(lockSum).QuoInt64(remainEpochs).TruncateInt()
}

func TestLockRewardAmtMatchesOriginal(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		lockedAmt, coinAmount, lockSum math.Int
		remainEpochs                   int64
	}{
		{"whole gauge to one lock", math.NewInt(100), math.NewInt(1000), math.NewInt(100), 1},
		{"half the lock sum", math.NewInt(50), math.NewInt(1000), math.NewInt(100), 1},
		{"truncates", math.NewInt(1), math.NewInt(1000), math.NewInt(3), 1},
		{"truncates to zero", math.NewInt(1), math.NewInt(1), math.NewInt(3), 7},
		{"spread over epochs", math.NewInt(7), math.NewInt(1000), math.NewInt(13), 30},
		{"empty lock", math.NewInt(0), math.NewInt(1000), math.NewInt(100), 1},
		{
			// lockedAmt * coinAmount is 2^256 - 2^129 + 1, the largest product math.Int.Mul accepts
			"largest amounts the original survives",
			maxFactor,
			maxFactor,
			maxFactor,
			1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t,
				oldLockRewardAmt(tc.lockedAmt, tc.coinAmount, tc.lockSum, tc.remainEpochs).String(),
				lockRewardAmt(tc.lockedAmt, tc.coinAmount, tc.lockSum, tc.remainEpochs).String(),
			)
		})
	}

	// the original panics only when lockedAmt * coinAmount passes math.Int's 256 bit ceiling. The extra factor of
	// 10^18 which ToLegacyDec applies does not move that ceiling, because a LegacyDec holds up to 2^256 * 10^18.
	// So the random inputs go right up to it: two factors under 2^128 multiply to under 2^256.
	bound := new(big.Int).Lsh(big.NewInt(1), 128)
	r := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed keeps the failing case reproducible
	for range 500 {
		lockSum := math.NewIntFromBigInt(new(big.Int).Add(big.NewInt(1), new(big.Int).Rand(r, bound)))
		lockedAmt := math.NewIntFromBigInt(new(big.Int).Rand(r, lockSum.BigInt()))
		coinAmount := math.NewIntFromBigInt(new(big.Int).Rand(r, bound))
		remainEpochs := r.Int63n(100) + 1

		require.Equal(t,
			oldLockRewardAmt(lockedAmt, coinAmount, lockSum, remainEpochs).String(),
			lockRewardAmt(lockedAmt, coinAmount, lockSum, remainEpochs).String(),
			"lockedAmt=%s coinAmount=%s lockSum=%s remainEpochs=%d", lockedAmt, coinAmount, lockSum, remainEpochs,
		)
	}
}

// pins where the original blows up, which is what bounds the inputs above
func TestOldLockRewardAmtPanicBoundary(t *testing.T) {
	overBound := math.NewIntFromBigInt(new(big.Int).Lsh(big.NewInt(1), 128)) // 2^128, one more bit than maxFactor

	require.NotPanics(t, func() { oldLockRewardAmt(maxFactor, maxFactor, maxFactor, 1) })
	require.Panics(t, func() { oldLockRewardAmt(overBound, overBound, overBound, 1) })
	require.NotPanics(t, func() { lockRewardAmt(overBound, overBound, overBound, 1) })
}

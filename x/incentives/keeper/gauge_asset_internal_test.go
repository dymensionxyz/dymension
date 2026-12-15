package keeper

import (
	"math/big"
	"math/rand"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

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
			"largest amounts the original survives",
			math.NewIntWithDecimal(1, 18),
			math.NewIntWithDecimal(1, 18),
			math.NewIntWithDecimal(1, 18),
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

	// the original overflows once lockedAmt * coinAmount * 10^18 passes 256 bits, so the random inputs stay well
	// inside that: 2^80 * 2^80 * 10^18 is about 2^220
	r := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed keeps the failing case reproducible
	for range 500 {
		lockSum := math.NewIntFromBigInt(new(big.Int).Add(big.NewInt(1), new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), 80))))
		lockedAmt := math.NewIntFromBigInt(new(big.Int).Rand(r, lockSum.BigInt()))
		coinAmount := math.NewIntFromBigInt(new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), 80)))
		remainEpochs := r.Int63n(100) + 1

		require.Equal(t,
			oldLockRewardAmt(lockedAmt, coinAmount, lockSum, remainEpochs).String(),
			lockRewardAmt(lockedAmt, coinAmount, lockSum, remainEpochs).String(),
			"lockedAmt=%s coinAmount=%s lockSum=%s remainEpochs=%d", lockedAmt, coinAmount, lockSum, remainEpochs,
		)
	}
}

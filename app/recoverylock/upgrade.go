package recoverylock

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// ValidateUpgrade binds the compiled activation height to the governance plan.
func ValidateUpgrade(ctx sdk.Context, height int64) error {
	cfg := MustConfig(ctx.ChainID())
	if cfg == nil {
		return nil
	}
	if height != cfg.height {
		return fmt.Errorf("recovery lock activation height %d differs from upgrade height %d", cfg.height, height)
	}
	if ctx.BlockTime().Unix() >= cfg.expiry {
		return refused("the manifest expires at or before the upgrade block")
	}
	return nil
}

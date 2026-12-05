package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
)

// Migrator handles in-place x/eibc store migrations.
type Migrator struct {
	k Keeper
}

// NewMigrator returns an x/eibc store migrator.
func NewMigrator(k Keeper) Migrator {
	return Migrator{k: k}
}

// Migrate1to2 initializes the reputation weighting params added at version 2.
func (m Migrator) Migrate1to2(ctx sdk.Context) error {
	params := m.k.GetParams(ctx)
	defaults := types.DefaultParams()
	params.ReputationWeightingEnabled = defaults.ReputationWeightingEnabled
	params.ReputationWeightFloor = defaults.ReputationWeightFloor
	params.ReputationBaselineScore = defaults.ReputationBaselineScore
	m.k.SetParams(ctx, params)
	return nil
}

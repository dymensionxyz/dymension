package v6

import (
	"context"

	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"

	"github.com/dymensionxyz/dymension/v3/app/recoverylock"
	"github.com/dymensionxyz/dymension/v3/app/upgrades"
)

const UpgradeName = "v6"

var Upgrade = upgrades.Upgrade{
	Name: UpgradeName,
	CreateHandler: func(*module.Manager, module.Configurator, *upgrades.UpgradeKeepers) upgradetypes.UpgradeHandler {
		return func(ctx context.Context, plan upgradetypes.Plan, versions module.VersionMap) (module.VersionMap, error) {
			return versions, recoverylock.ValidateUpgrade(sdk.UnwrapSDKContext(ctx), plan.Height)
		}
	},
}

package cli

import (
	"strings"
	"testing"
)

func TestCreateIRORejectsNonFiniteLiquidityPart(t *testing.T) {
	for _, value := range []string{"NaN", "+Inf", "-Inf", "-0.1", "1.1"} {
		t.Run(value, func(t *testing.T) {
			cmd := CmdCreateIRO()
			if err := cmd.Flags().Set(FlagLiquidityPart, value); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Flags().Set(FlagBondingCurve, "1,1,0"); err != nil {
				t.Fatal(err)
			}
			err := cmd.RunE(cmd, []string{"rollapp_1234-1", "1000000000000000000", "24h"})
			if err == nil || !strings.Contains(err.Error(), "liquidity-part") {
				t.Fatalf("got %v, want liquidity validation error", err)
			}
		})
	}
}

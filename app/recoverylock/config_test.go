package recoverylock

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	appparams "github.com/dymensionxyz/dymension/v3/app/params"
)

func TestRecoveryLockManifest(t *testing.T) {
	require.Equal(t, appparams.AccountAddressPrefix, addressPrefix)
	keys := make([]string, 0, len(manifestKeys))
	for i := 0; i < reflect.TypeFor[manifest]().NumField(); i++ {
		keys = append(keys, reflect.TypeFor[manifest]().Field(i).Tag.Get("json"))
	}
	slices.Sort(keys)
	require.Equal(t, manifestKeys, keys)
	require.Nil(t, MustConfig("dymension_100-1"))
	require.Panics(t, func() { MustConfig(ChainID) })

	timingSet := bytes.Replace(paramsFile, []byte(`"SET_BEFORE_TAG"`), []byte(`25`), 1)
	timingSet = bytes.Replace(timingSet, []byte(`"SET_BEFORE_TAG"`), []byte(`1893456000`), 1)
	cfg, err := parseManifest(timingSet, listedFile, false)
	require.NoError(t, err)
	require.Len(t, cfg.listed, 3468)
	require.Len(t, cfg.payers, 2)

	badCases := []struct {
		name string
		raw  []byte
		list []byte
	}{
		{"duplicate key", bytes.Replace(timingSet, []byte(`"list_count":`), []byte(`"list_count": 1, "list_count":`), 1), listedFile},
		{"test values", bytes.Replace(timingSet, []byte("false"), []byte("true"), 1), listedFile},
		{"case mismatch", bytes.Replace(timingSet, []byte("list_count"), []byte("LIST_COUNT"), 1), listedFile},
		{"checksum mismatch", timingSet, append(bytes.Clone(listedFile), 'x')},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseManifest(tc.raw, tc.list, false)
			require.Error(t, err)
		})
	}
}

func TestRecoveryLockWindow(t *testing.T) {
	lock := New(&Config{height: 25, expiry: 100}, nil, nil)
	ctx := sdk.Context{}.WithChainID(ChainID).WithBlockTime(time.Unix(99, 0))
	require.False(t, lock.active(ctx.WithBlockHeight(24)))
	require.True(t, lock.active(ctx.WithBlockHeight(25)))
	require.False(t, lock.active(ctx.WithBlockHeight(25).WithBlockTime(time.Unix(100, 0))))
	require.False(t, lock.active(ctx.WithBlockHeight(25).WithChainID("dymension_100-1")))
}

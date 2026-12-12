package types

import (
	"testing"

	"github.com/cosmos/cosmos-sdk/codec/unknownproto"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/descriptorpb"
)

// nestedDescriptorProto encodes levels DescriptorProtos, each the nested_type
// of its parent: an ordinary self-recursive field with no Any in between.
func nestedDescriptorProto(levels int) []byte {
	bz := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "x")
	for i := 1; i < levels; i++ {
		wrapped := protowire.AppendTag(nil, 3, protowire.BytesType)
		bz = protowire.AppendBytes(wrapped, bz)
	}
	return bz
}

// TestScanRecursionLimitOrdinaryFields pins that descent through ordinary
// message fields is bounded, and at exactly the depth the SDK's unknown-field
// check, which runs on the same bytes, starts rejecting.
func TestScanRecursionLimitOrdinaryFields(t *testing.T) {
	md, ok := descriptorByName("google.protobuf.DescriptorProto")
	require.True(t, ok)
	s := scanner{}

	for _, tc := range []struct {
		levels  int
		wantErr bool
	}{
		{levels: ScanRecursionLimit, wantErr: false},
		{levels: ScanRecursionLimit + 1, wantErr: true},
		{levels: 3 * ScanRecursionLimit, wantErr: true},
	} {
		bz := nestedDescriptorProto(tc.levels)

		err := s.message(md, bz, ScanRecursionLimit)
		_, sdkErr := unknownproto.RejectUnknownFields(bz, &descriptorpb.DescriptorProto{}, true, nil)
		if tc.wantErr {
			require.ErrorContains(t, err, "recursion limit", "levels %d", tc.levels)
			require.Error(t, sdkErr, "levels %d", tc.levels)
		} else {
			require.NoError(t, err, "levels %d", tc.levels)
			require.NoError(t, sdkErr, "levels %d", tc.levels)
		}
	}
}

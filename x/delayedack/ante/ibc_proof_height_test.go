package ante_test

import (
	"context"
	"testing"

	"cosmossdk.io/collections"
	"cosmossdk.io/log"
	cometbftproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
	"github.com/dymensionxyz/dymension/v3/x/delayedack/ante"
)

// stubList answers the gate without a store, so the decorator can be tested with a bare context
type stubList struct {
	active bool
}

func (l stubList) Has(_ context.Context, key string) (bool, error) {
	return l.active && key == activation.DoneMarker, nil
}

func (l stubList) Set(context.Context, string) error { return nil }

func (l stubList) Walk(context.Context, collections.Ranger[string], func(string) (bool, error)) error {
	return nil
}

func recvPacketMsg(seq uint64, h clienttypes.Height) *channeltypes.MsgRecvPacket {
	return &channeltypes.MsgRecvPacket{
		Packet: channeltypes.Packet{
			Sequence:           seq,
			SourcePort:         "transfer",
			SourceChannel:      "channel-1",
			DestinationPort:    "transfer",
			DestinationChannel: "channel-0",
		},
		ProofHeight: h,
	}
}

// A tx may contain the same packet more than once, including nested inside a msg which is never executed
// (e.g. a gov/group proposal). The proof height stored for the packet decides when its dispute period ends,
// so a second occurrence must not be allowed to override the first one. The rejection only applies once the
// activation gate is open: before that the decorator has to behave exactly like the previous release.
func TestIBCProofHeightDecoratorConflictingProofHeight(t *testing.T) {
	for _, tc := range []struct {
		name   string
		msgs   []*channeltypes.MsgRecvPacket
		expErr bool
	}{
		{
			name: "same packet, different proof height",
			msgs: []*channeltypes.MsgRecvPacket{
				recvPacketMsg(1, clienttypes.NewHeight(1, 1121)),
				recvPacketMsg(1, clienttypes.NewHeight(1, 212)),
			},
			expErr: true,
		},
		{
			name: "same packet, same proof height",
			msgs: []*channeltypes.MsgRecvPacket{
				recvPacketMsg(1, clienttypes.NewHeight(1, 1121)),
				recvPacketMsg(1, clienttypes.NewHeight(1, 1121)),
			},
			expErr: false,
		},
		{
			name: "different packets",
			msgs: []*channeltypes.MsgRecvPacket{
				recvPacketMsg(1, clienttypes.NewHeight(1, 1121)),
				recvPacketMsg(2, clienttypes.NewHeight(1, 212)),
			},
			expErr: false,
		},
	} {
		for _, active := range []bool{false, true} {
			name := tc.name
			if !active {
				name += ", gate closed"
			}
			t.Run(name, func(t *testing.T) {
				d := ante.NewIBCProofHeightDecorator(activation.NewGate(func() activation.DisableList {
					return stubList{active: active}
				}))

				ctx := sdk.NewContext(nil, cometbftproto.Header{}, false, log.NewNopLogger())
				var err error
				for _, m := range tc.msgs {
					ctx, err = d.InnerCallback(ctx, m, false, 0)
					if err != nil {
						break
					}
				}
				if tc.expErr && active {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}

				if active {
					return
				}
				// with the gate closed the previous release's behaviour has to hold: the last occurrence wins
				last := tc.msgs[len(tc.msgs)-1]
				got, err := ante.UnpackPacketProofHeight(ctx, last.Packet, commontypes.RollappPacket_ON_RECV)
				require.NoError(t, err)
				require.Equal(t, last.ProofHeight.RevisionHeight, got)
			})
		}
	}
}

package keeper_test

import (
	"strconv"
	"testing"
	"time"

	cmtcrypto "github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	comettypes "github.com/cometbft/cometbft/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ibcclienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	"github.com/cosmos/ibc-go/v8/modules/core/exported"
	ibcsolomachine "github.com/cosmos/ibc-go/v8/modules/light-clients/06-solomachine"
	ibctm "github.com/cosmos/ibc-go/v8/modules/light-clients/07-tendermint"
	keepertest "github.com/dymensionxyz/dymension/v3/testutil/keeper"
	"github.com/dymensionxyz/dymension/v3/x/lightclient/keeper"
	rollapptypes "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/stretchr/testify/require"
)

func ConvertValidator(src comettypes.Validator) *cmtproto.Validator {
	// TODO: surely this must already exist somewhere

	pk, err := cryptocodec.FromTmPubKeyInterface(src.PubKey)
	if err != nil {
		panic(err)
	}
	pkP, err := cryptocodec.ToTmProtoPublicKey(pk)
	if err != nil {
		panic(err)
	}
	dst := &cmtproto.Validator{
		Address:          src.Address,
		VotingPower:      src.VotingPower,
		ProposerPriority: src.ProposerPriority,
		PubKey:           pkP,
	}
	return dst
}

func ConvertValidatorSet(src *comettypes.ValidatorSet) *cmtproto.ValidatorSet {
	// TODO: surely this must already exist somewhere

	if src == nil {
		return nil
	}

	dst := &cmtproto.ValidatorSet{
		Validators: make([]*cmtproto.Validator, len(src.Validators)),
	}

	for i, validator := range src.Validators {
		dst.Validators[i] = ConvertValidator(*validator)
	}
	dst.TotalVotingPower = src.TotalVotingPower()
	dst.Proposer = ConvertValidator(*src.Proposer)

	return dst
}

func TestHandleMsgUpdateClientGood(t *testing.T) {
	for _, active := range []bool{false, true} {
		t.Run("gate active: "+strconv.FormatBool(active), func(t *testing.T) {
			handleMsgUpdateClientGood(t, active)
		})
	}
}

func handleMsgUpdateClientGood(t *testing.T, gateActive bool) {
	k, ctx := keepertest.LightClientKeeper(t)
	testClientStates := map[string]exported.ClientState{
		"non-tm-client-id": &ibcsolomachine.ClientState{},
	}
	testClientStates[keepertest.CanonClientID] = &ibctm.ClientState{
		ChainId: keepertest.DefaultRollapp,
	}

	blocktimestamp := time.Unix(1724392989, 0)
	var trustedVals *cmtproto.ValidatorSet
	signedHeader := &cmtproto.SignedHeader{
		Header: &cmtproto.Header{
			AppHash:            []byte("appHash"),
			ProposerAddress:    keepertest.Alice.MustProposerAddr(),
			Time:               blocktimestamp,
			ValidatorsHash:     keepertest.Alice.MustValsetHash(),
			NextValidatorsHash: keepertest.Alice.MustValsetHash(),
			Height:             1,
		},
		Commit: &cmtproto.Commit{},
	}
	header := ibctm.Header{
		SignedHeader:      signedHeader,
		ValidatorSet:      ConvertValidatorSet(keepertest.Alice.MustValset()),
		TrustedHeight:     ibcclienttypes.MustParseHeight("1-1"),
		TrustedValidators: trustedVals,
	}

	rollapps := map[string]rollapptypes.Rollapp{
		keepertest.DefaultRollapp: {
			RollappId: keepertest.DefaultRollapp,
		},
	}
	stateInfos := map[string]map[uint64]rollapptypes.StateInfo{
		keepertest.DefaultRollapp: {
			1: {
				Sequencer: keepertest.Alice.Address,
				StateInfoIndex: rollapptypes.StateInfoIndex{
					Index: 1,
				},
				StartHeight: 1,
				NumBlocks:   2,
				BDs: rollapptypes.BlockDescriptors{
					BD: []rollapptypes.BlockDescriptor{
						{
							Height:    1,
							StateRoot: []byte("appHash"),
							Timestamp: header.Header.Time,
						},
						{
							Height:    2,
							StateRoot: []byte("appHash2"),
							Timestamp: header.Header.Time.Add(1),
						},
					},
				},
			},
		},
	}

	ibcclientKeeper := NewMockIBCClientKeeper(testClientStates)
	ibcchannelKeeper := NewMockIBCChannelKeeper(nil)
	rollappKeeper := NewMockRollappKeeper(rollapps, stateInfos)
	ibcMsgDecorator := keeper.NewIBCMessagesDecorator(*k, ibcclientKeeper, ibcchannelKeeper, rollappKeeper, testGate(gateActive))
	clientMsg, err := ibcclienttypes.PackClientMessage(&header)
	require.NoError(t, err)
	msg := &ibcclienttypes.MsgUpdateClient{
		ClientId:      keepertest.CanonClientID,
		ClientMessage: clientMsg,
		Signer:        "relayerAddr",
	}
	err = ibcMsgDecorator.HandleMsgUpdateClient(ctx, msg)
	require.NoError(t, err)
}

// A sequencer may be registered with any ed25519 key, including a foreign chain's validator key. Before the gate
// opens that squatted key blocks every update of the foreign chain's client; after it, the sequencer only counts
// for clients of its own rollapp.
func TestHandleMsgUpdateClientSquattedProposerOnForeignClient(t *testing.T) {
	const (
		foreignClient = "07-tendermint-10"
		otherRollapp  = "other_1234-1"
	)

	newMsg := func(t *testing.T, proposer []byte, vs *cmtproto.ValidatorSet) *ibcclienttypes.MsgUpdateClient {
		t.Helper()
		header := ibctm.Header{
			SignedHeader: &cmtproto.SignedHeader{
				Header: &cmtproto.Header{
					AppHash:            []byte("appHash"),
					ProposerAddress:    proposer,
					Time:               time.Unix(1724392989, 0),
					ValidatorsHash:     keepertest.Alice.MustValsetHash(),
					NextValidatorsHash: keepertest.Alice.MustValsetHash(),
					Height:             5,
				},
				Commit: &cmtproto.Commit{},
			},
			ValidatorSet:  vs,
			TrustedHeight: ibcclienttypes.MustParseHeight("1-1"),
		}
		clientMsg, err := ibcclienttypes.PackClientMessage(&header)
		require.NoError(t, err)
		return &ibcclienttypes.MsgUpdateClient{ClientId: foreignClient, ClientMessage: clientMsg, Signer: "relayerAddr"}
	}

	// chainID is what the client under update is a client of, canonicalFor names the rollapp the client is the
	// canonical client of, if any. An empty chainID leaves the client state out of the store altogether.
	newDecorator := func(t *testing.T, gateActive bool, chainID, canonicalFor string) (keeper.IBCMessagesDecorator, sdk.Context) {
		t.Helper()
		k, ctx := keepertest.LightClientKeeper(t)
		clientStates := map[string]exported.ClientState{}
		if chainID != "" {
			clientStates[foreignClient] = &ibctm.ClientState{ChainId: chainID}
		}
		if canonicalFor != "" {
			k.SetCanonicalClient(ctx, canonicalFor, foreignClient)
		}
		rollapps := map[string]rollapptypes.Rollapp{
			keepertest.DefaultRollapp: {
				RollappId: keepertest.DefaultRollapp,
				Revisions: []rollapptypes.Revision{{Number: 1}},
			},
			otherRollapp: {
				RollappId: otherRollapp,
				Revisions: []rollapptypes.Revision{{Number: 1}},
			},
		}
		dec := keeper.NewIBCMessagesDecorator(*k, NewMockIBCClientKeeper(clientStates), NewMockIBCChannelKeeper(nil),
			NewMockRollappKeeper(rollapps, nil), testGate(gateActive))
		return dec, ctx
	}

	squattedMsg := func(t *testing.T) *ibcclienttypes.MsgUpdateClient {
		t.Helper()
		return newMsg(t, keepertest.Alice.MustProposerAddr(), ConvertValidatorSet(keepertest.Alice.MustValset()))
	}

	// the squatted key made the foreign chain's own update fail the rollapp revision check, which the foreign chain
	// can never satisfy
	t.Run("gate active: false", func(t *testing.T) {
		dec, ctx := newDecorator(t, false, "noble-1", "")
		err := dec.HandleMsgUpdateClient(ctx, squattedMsg(t))
		require.ErrorIs(t, err, gerrc.ErrFailedPrecondition)
		require.ErrorContains(t, err, "client update revision mismatch (expected: 1 , actual: 0)")
	})

	t.Run("gate active: true", func(t *testing.T) {
		dec, ctx := newDecorator(t, true, "noble-1", "")
		require.NoError(t, dec.HandleMsgUpdateClient(ctx, squattedMsg(t)))
	})

	// scoping the sequencer to its own rollapp must not let a sequencer of one rollapp update another rollapp's
	// canonical client
	t.Run("canonical client of a different rollapp", func(t *testing.T) {
		dec, ctx := newDecorator(t, true, otherRollapp, otherRollapp)
		err := dec.HandleMsgUpdateClient(ctx, squattedMsg(t))
		require.ErrorIs(t, err, gerrc.ErrInvalidArgument)
		require.ErrorContains(t, err, "update canonical client with non sequencer header")
	})

	// a client with no client state cannot be shown to belong to the sequencer's rollapp, so the header counts as a
	// non sequencer header
	t.Run("client state missing", func(t *testing.T) {
		dec, ctx := newDecorator(t, true, "", keepertest.DefaultRollapp)
		err := dec.HandleMsgUpdateClient(ctx, squattedMsg(t))
		require.ErrorIs(t, err, gerrc.ErrInvalidArgument)
		require.ErrorContains(t, err, "update canonical client with non sequencer header")
	})

	// control: a proposer which is not a sequencer at all was always accepted
	t.Run("proposer is not a sequencer", func(t *testing.T) {
		for _, active := range []bool{false, true} {
			dec, ctx := newDecorator(t, active, "noble-1", "")
			other := cmtcrypto.GenPrivKey().PubKey()
			vs := ConvertValidatorSet(keepertest.Alice.MustValset())
			vs.Proposer.Address = other.Address()
			require.NoError(t, dec.HandleMsgUpdateClient(ctx, newMsg(t, other.Address(), vs)))
		}
	})
}

// TODO: bring back the rest of the old tests https://github.com/dymensionxyz/dymension/issues/1364

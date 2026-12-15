package keeper_test

import (
	"context"

	"cosmossdk.io/collections"
	"cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"
	"github.com/cosmos/ibc-go/v8/modules/core/exported"

	ibcclienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	ibcconnectiontypes "github.com/cosmos/ibc-go/v8/modules/core/03-connection/types"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
	rollapptypes "github.com/dymensionxyz/dymension/v3/x/rollapp/types"
)

// these unit tests build the keeper from mocks, so there is no circuit breaker store to hold the gate's marker
type mockDisableList map[string]bool

func (m mockDisableList) Has(_ context.Context, key string) (bool, error) { return m[key], nil }

func (m mockDisableList) Set(_ context.Context, key string) error { m[key] = true; return nil }

func (m mockDisableList) Walk(_ context.Context, _ collections.Ranger[string], walkFunc func(key string) (bool, error)) error {
	for k := range m {
		stop, err := walkFunc(k)
		if stop || err != nil {
			return err
		}
	}
	return nil
}

func testGate(active bool) activation.Gate {
	list := mockDisableList{}
	if active {
		list[activation.DoneMarker] = true
	}
	return activation.NewGate(func() activation.DisableList { return list })
}

type MockRollappKeeper struct {
	rollapps   map[string]rollapptypes.Rollapp
	stateInfos map[string]map[uint64]rollapptypes.StateInfo
}

// GetLatestStateInfoIndex implements types.RollappKeeperExpected.
func (m *MockRollappKeeper) GetLatestStateInfoIndex(ctx sdk.Context, rollappId string) (rollapptypes.StateInfoIndex, bool) {
	panic("unimplemented")
}

func (m *MockRollappKeeper) IsFirstHeightOfLatestFork(ctx sdk.Context, rollappId string, revision, height uint64) bool {
	panic("implement me")
}

func (m *MockRollappKeeper) GetLatestHeight(ctx sdk.Context, rollappId string) (uint64, bool) {
	panic("implement me")
}

// GetLatestStateInfo implements types.RollappKeeperExpected.
func (m *MockRollappKeeper) GetLatestStateInfo(ctx sdk.Context, rollappId string) (rollapptypes.StateInfo, bool) {
	return rollapptypes.StateInfo{}, false
}

func NewMockRollappKeeper(rollapps map[string]rollapptypes.Rollapp, stateInfos map[string]map[uint64]rollapptypes.StateInfo) *MockRollappKeeper {
	return &MockRollappKeeper{
		rollapps:   rollapps,
		stateInfos: stateInfos,
	}
}

func (m *MockRollappKeeper) GetRollapp(ctx sdk.Context, rollappId string) (val rollapptypes.Rollapp, found bool) {
	val, found = m.rollapps[rollappId]
	return val, found
}

func (m *MockRollappKeeper) SetRollapp(ctx sdk.Context, rollapp rollapptypes.Rollapp) {
	m.rollapps[rollapp.RollappId] = rollapp
}

func (m *MockRollappKeeper) FindStateInfoByHeight(ctx sdk.Context, rollappId string, height uint64) (*rollapptypes.StateInfo, error) {
	stateInfos, found := m.stateInfos[rollappId]
	if !found {
		return nil, rollapptypes.ErrUnknownRollappID
	}
	stateInfo, found := stateInfos[height]
	if !found {
		return nil, rollapptypes.ErrNotFound
	}
	return &stateInfo, nil
}

func (m *MockRollappKeeper) GetStateInfo(ctx sdk.Context, rollappId string, index uint64) (val rollapptypes.StateInfo, found bool) {
	stateInfos, found := m.stateInfos[rollappId]
	if !found {
		return val, false
	}
	val, found = stateInfos[index]
	return val, found
}

func (m *MockRollappKeeper) HardFork(ctx sdk.Context, rollappID string, fraudHeight uint64) error {
	return nil
}

type MockIBCClientKeeper struct {
	clientStates map[string]exported.ClientState
}

// IterateConsensusStates implements types.IBCClientKeeperExpected.
func (m *MockIBCClientKeeper) IterateConsensusStates(ctx sdk.Context, cb func(clientID string, cs ibcclienttypes.ConsensusStateWithHeight) bool) {
	panic("unimplemented")
}

// ClientStore implements types.IBCClientKeeperExpected.
func (m *MockIBCClientKeeper) ClientStore(ctx sdk.Context, clientID string) types.KVStore {
	panic("unimplemented")
}

func NewMockIBCClientKeeper(cs map[string]exported.ClientState) *MockIBCClientKeeper {
	return &MockIBCClientKeeper{
		clientStates: cs,
	}
}

func (m *MockIBCClientKeeper) GetClientConsensusState(ctx sdk.Context, clientID string, height exported.Height) (exported.ConsensusState, bool) {
	return nil, false
}

func (m *MockIBCClientKeeper) GetClientState(ctx sdk.Context, clientID string) (exported.ClientState, bool) {
	val, found := m.clientStates[clientID]
	return val, found
}

func (m *MockIBCClientKeeper) IterateClientStates(ctx sdk.Context, prefix []byte, cb func(clientID string, cs exported.ClientState) bool) {
}

func (m *MockIBCClientKeeper) ConsensusStateHeights(c context.Context, req *ibcclienttypes.QueryConsensusStateHeightsRequest) (*ibcclienttypes.QueryConsensusStateHeightsResponse, error) {
	return nil, nil
}

type MockIBCChannelKeeper struct {
	channelConnections map[string]ibcconnectiontypes.ConnectionEnd
}

func (m *MockIBCChannelKeeper) GetChannel(ctx sdk.Context, portID, channelID string) (channeltypes.Channel, bool) {
	// TODO implement me
	panic("implement me")
}

func NewMockIBCChannelKeeper(connections map[string]ibcconnectiontypes.ConnectionEnd) *MockIBCChannelKeeper {
	return &MockIBCChannelKeeper{
		channelConnections: connections,
	}
}

func (m *MockIBCChannelKeeper) GetChannelConnection(ctx sdk.Context, portID, channelID string) (string, exported.ConnectionI, error) {
	if portID == "transfer" {
		return "", m.channelConnections[channelID], nil
	}
	return "", nil, nil
}

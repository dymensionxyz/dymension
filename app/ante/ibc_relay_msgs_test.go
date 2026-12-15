package ante_test

import (
	storetypes "cosmossdk.io/store/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	govtypesv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/cosmos-sdk/x/group"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"
	connectiontypes "github.com/cosmos/ibc-go/v8/modules/core/03-connection/types"
	channeltypes "github.com/cosmos/ibc-go/v8/modules/core/04-channel/types"

	"github.com/dymensionxyz/dymension/v3/app/ante"
	"github.com/dymensionxyz/dymension/v3/x/common/activation"
)

// activationGate reads the app's real disable list, so a test which opens the gate exercises the same store read
// that a validator performs.
func (suite *AnteTestSuite) activationGate() activation.Gate {
	return activation.NewGate(func() activation.DisableList {
		return suite.app.CircuitBreakerKeeper.DisableList
	})
}

// caseCtx returns a context whose writes are thrown away, so opening the gate in one case cannot leak into the next
func (suite *AnteTestSuite) caseCtx(gateOpen bool) sdk.Context {
	ctx, _ := suite.ctx.CacheContext()
	if gateOpen {
		suite.Require().NoError(suite.app.CircuitBreakerKeeper.DisableList.Set(ctx, activation.DoneMarker))
	}
	return ctx
}

func relayMsgs() []sdk.Msg {
	return []sdk.Msg{
		&channeltypes.MsgRecvPacket{},
		&channeltypes.MsgAcknowledgement{},
		&channeltypes.MsgTimeout{},
		&channeltypes.MsgTimeoutOnClose{},
		&clienttypes.MsgUpdateClient{},
		&channeltypes.MsgChannelOpenTry{},
		&channeltypes.MsgChannelOpenAck{},
		&channeltypes.MsgChannelOpenConfirm{},
		&channeltypes.MsgChannelCloseConfirm{},
		&connectiontypes.MsgConnectionOpenTry{},
		&connectiontypes.MsgConnectionOpenAck{},
		&connectiontypes.MsgConnectionOpenConfirm{},
	}
}

func govProposal(inner ...*codectypes.Any) sdk.Msg {
	return &govtypesv1.MsgSubmitProposal{
		Messages:       inner,
		InitialDeposit: sdk.NewCoins(sdk.NewInt64Coin("stake", 1000)),
		Proposer:       "cosmos1...",
	}
}

func groupProposal(inner ...*codectypes.Any) sdk.Msg {
	return &group.MsgSubmitProposal{
		GroupPolicyAddress: "cosmos1...",
		Proposers:          []string{"cosmos1..."},
		Messages:           inner,
	}
}

func msgExec(inner ...*codectypes.Any) sdk.Msg {
	return &authz.MsgExec{Grantee: "cosmos1...", Msgs: inner}
}

// run applies the decorator to msgs and reports whether a leaf callback was reached
func (suite *AnteTestSuite) runInner(gateOpen bool, msgs ...sdk.Msg) (bool, error) {
	visited := false
	visit := func(ctx sdk.Context, msg sdk.Msg, simulate bool, depth int) (sdk.Context, error) {
		visited = true
		return ctx, nil
	}
	decorator := ante.NewInnerDecorator(suite.activationGate(), visit)
	_, err := decorator.AnteHandle(suite.caseCtx(gateOpen), &mockTx{msgs: msgs}, false,
		func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) { return ctx, nil })
	return visited, err
}

// The type urls are consensus critical: adding or removing one changes which txs the chain accepts.
func (suite *AnteTestSuite) TestIBCRelayMsgTypeURLsPinned() {
	suite.Require().Equal([]string{
		"/ibc.core.channel.v1.MsgRecvPacket",
		"/ibc.core.channel.v1.MsgAcknowledgement",
		"/ibc.core.channel.v1.MsgTimeout",
		"/ibc.core.channel.v1.MsgTimeoutOnClose",
		"/ibc.core.client.v1.MsgUpdateClient",
		"/ibc.core.channel.v1.MsgChannelOpenTry",
		"/ibc.core.channel.v1.MsgChannelOpenAck",
		"/ibc.core.channel.v1.MsgChannelOpenConfirm",
		"/ibc.core.channel.v1.MsgChannelCloseConfirm",
		"/ibc.core.connection.v1.MsgConnectionOpenTry",
		"/ibc.core.connection.v1.MsgConnectionOpenAck",
		"/ibc.core.connection.v1.MsgConnectionOpenConfirm",
	}, ante.IBCRelayMsgTypeURLs)
}

// A relayer sends relay msgs directly, or through an authz grant. Both execute in the tx the ante handler checked,
// so they stay accepted whatever the gate says.
func (suite *AnteTestSuite) TestInnerDecoratorRelayMsgOutsideProposalAccepted() {
	suite.SetupTestCheckTx(false)

	for _, m := range relayMsgs() {
		for _, gateOpen := range []bool{false, true} {
			suite.Run(sdk.MsgTypeURL(m)+suite.gateName(gateOpen), func() {
				visited, err := suite.runInner(gateOpen, m)
				suite.Require().NoError(err)
				suite.Require().True(visited, "callbacks must still run for a directly relayed msg")

				visited, err = suite.runInner(gateOpen, msgExec(packMsg(suite.T(), m)))
				suite.Require().NoError(err)
				suite.Require().True(visited, "callbacks must still run for a msg in a top level MsgExec")
			})
		}
	}
}

func (suite *AnteTestSuite) TestInnerDecoratorRelayMsgInProposalRejected() {
	suite.SetupTestCheckTx(false)

	wrappers := map[string]func(...*codectypes.Any) sdk.Msg{
		"gov":   govProposal,
		"group": groupProposal,
	}

	for name, wrap := range wrappers {
		for _, m := range relayMsgs() {
			for _, gateOpen := range []bool{false, true} {
				suite.Run(name+" "+sdk.MsgTypeURL(m)+suite.gateName(gateOpen), func() {
					visited, err := suite.runInner(gateOpen, wrap(packMsg(suite.T(), m)))
					if !gateOpen {
						suite.Require().NoError(err, "v4.0.3 accepted this")
						suite.Require().True(visited)
						return
					}
					suite.Require().Error(err)
					suite.Require().Contains(err.Error(), "cannot be put in a proposal")
					suite.Require().Contains(err.Error(), sdk.MsgTypeURL(m))
					suite.Require().False(visited, "callbacks must not run for a msg which never executes")
				})
			}
		}
	}
}

// An inner MsgExec does not launder a relay msg out of the proposal it sits in.
func (suite *AnteTestSuite) TestInnerDecoratorRelayMsgInExecInProposalRejected() {
	suite.SetupTestCheckTx(false)

	msg := &channeltypes.MsgRecvPacket{}
	for _, tc := range []struct {
		name string
		msg  sdk.Msg
	}{
		{"exec in gov proposal", govProposal(packMsg(suite.T(), msgExec(packMsg(suite.T(), msg))))},
		{"exec in group proposal", groupProposal(packMsg(suite.T(), msgExec(packMsg(suite.T(), msg))))},
		{"gov proposal in exec", msgExec(packMsg(suite.T(), govProposal(packMsg(suite.T(), msg))))},
	} {
		for _, gateOpen := range []bool{false, true} {
			suite.Run(tc.name+suite.gateName(gateOpen), func() {
				_, err := suite.runInner(gateOpen, tc.msg)
				if gateOpen {
					suite.Require().ErrorContains(err, "cannot be put in a proposal")
				} else {
					suite.Require().NoError(err)
				}
			})
		}
	}
}

// Governance keeps every msg it legitimately needs, including the two IBC client msgs which carry no proof.
func (suite *AnteTestSuite) TestInnerDecoratorProposalWithoutRelayMsgAccepted() {
	suite.SetupTestCheckTx(false)

	allowed := []sdk.Msg{
		&banktypes.MsgSend{FromAddress: "cosmos1...", ToAddress: "cosmos1...", Amount: sdk.NewCoins(sdk.NewInt64Coin("stake", 1))},
		&clienttypes.MsgRecoverClient{},
		&clienttypes.MsgIBCSoftwareUpgrade{},
		&channeltypes.MsgChannelOpenInit{},
		&channeltypes.MsgChannelCloseInit{},
		&connectiontypes.MsgConnectionOpenInit{},
		&clienttypes.MsgCreateClient{},
	}

	for _, m := range allowed {
		for _, gateOpen := range []bool{false, true} {
			suite.Run(sdk.MsgTypeURL(m)+suite.gateName(gateOpen), func() {
				visited, err := suite.runInner(gateOpen, govProposal(packMsg(suite.T(), m)))
				suite.Require().NoError(err)
				suite.Require().True(visited)

				visited, err = suite.runInner(gateOpen, groupProposal(packMsg(suite.T(), m)))
				suite.Require().NoError(err)
				suite.Require().True(visited)
			})
		}
	}
}

// The closed gate must charge nothing: v4.0.3 did not read the disable list here, and a tx whose gas used changes
// would break consensus with nodes still on that release.
func (suite *AnteTestSuite) TestInnerDecoratorClosedGateConsumesNoGas() {
	suite.SetupTestCheckTx(false)

	// the worst case for the new code: the gate is read because the msg is a relay msg inside a proposal
	msgs := []sdk.Msg{govProposal(packMsg(suite.T(), &channeltypes.MsgRecvPacket{}))}

	const callbackGas = 42
	for _, tc := range []struct {
		name     string
		callback ante.InnerCallback
		expGas   uint64
	}{
		{
			name:     "no callbacks",
			callback: nil,
			expGas:   0,
		},
		{
			name: "callback consuming gas",
			callback: func(ctx sdk.Context, msg sdk.Msg, simulate bool, depth int) (sdk.Context, error) {
				ctx.GasMeter().ConsumeGas(callbackGas, "test")
				return ctx, nil
			},
			expGas: callbackGas,
		},
	} {
		suite.Run(tc.name, func() {
			var callbacks []ante.InnerCallback
			if tc.callback != nil {
				callbacks = append(callbacks, tc.callback)
			}
			decorator := ante.NewInnerDecorator(suite.activationGate(), callbacks...)

			ctx := suite.caseCtx(false).WithGasMeter(storetypes.NewGasMeter(1_000_000))
			_, err := decorator.AnteHandle(ctx, &mockTx{msgs: msgs}, false,
				func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) { return ctx, nil })
			suite.Require().NoError(err)
			suite.Require().Equal(tc.expGas, ctx.GasMeter().GasConsumed())
		})
	}
}

func (suite *AnteTestSuite) gateName(open bool) string {
	if open {
		return ", gate open"
	}
	return ", gate closed"
}

package types_test

import (
	"reflect"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
	"github.com/dymensionxyz/dymension/v3/x/common/tee"
)

func TestAgentProtoDescriptorCompatibility(t *testing.T) {
	require.NotEmpty(t, proto.FileDescriptor("dymensionxyz/dymension/agent/agent.proto"))
	require.NotEmpty(t, proto.FileDescriptor("dymensionxyz/dymension/agent/d.proto"))
	require.NotEmpty(t, proto.FileDescriptor("dymensionxyz/dymension/agent/events.proto"))
	require.NotEmpty(t, proto.FileDescriptor("dymensionxyz/dymension/agent/validation.proto"))
}

func TestAgentProtoFieldCompatibility(t *testing.T) {
	tests := []struct {
		message any
		fields  map[string]fieldContract
	}{
		{types.Agent{}, map[string]fieldContract{
			"Id":                  {"bytes,1,opt,name=id,proto3", reflect.TypeOf("")},
			"Policy":              {"bytes,2,opt,name=policy,proto3", reflect.TypeOf(tee.Policy{})},
			"Active":              {"varint,3,opt,name=active,proto3", reflect.TypeOf(false)},
			"ActionSeq":           {"varint,4,opt,name=action_seq,json=actionSeq,proto3", reflect.TypeOf(uint64(0))},
			"Owner":               {"bytes,5,opt,name=owner,proto3", reflect.TypeOf("")},
			"PendingPolicy":       {"bytes,6,opt,name=pending_policy,json=pendingPolicy,proto3", reflect.TypeOf((*tee.Policy)(nil))},
			"PendingPolicyHeight": {"varint,7,opt,name=pending_policy_height,json=pendingPolicyHeight,proto3", reflect.TypeOf(int64(0))},
			"SpendDenom":          {"bytes,8,opt,name=spend_denom,json=spendDenom,proto3", reflect.TypeOf("")},
			"SpendLimitPerWindow": {"bytes,9,opt,name=spend_limit_per_window,json=spendLimitPerWindow,proto3,customtype=cosmossdk.io/math.Int", reflect.TypeOf(math.Int{})},
			"SpendWindowBlocks":   {"varint,10,opt,name=spend_window_blocks,json=spendWindowBlocks,proto3", reflect.TypeOf(uint64(0))},
			"SpendWindowStartHeight": {
				"varint,11,opt,name=spend_window_start_height,json=spendWindowStartHeight,proto3",
				reflect.TypeOf(uint64(0)),
			},
			"SpendWindowSpent": {
				"bytes,12,opt,name=spend_window_spent,json=spendWindowSpent,proto3,customtype=cosmossdk.io/math.Int",
				reflect.TypeOf(math.Int{}),
			},
			"SpendRecipientAllowlist": {"bytes,13,rep,name=spend_recipient_allowlist,json=spendRecipientAllowlist,proto3", reflect.TypeOf([]string(nil))},
			"LastActionHeight":        {"varint,14,opt,name=last_action_height,json=lastActionHeight,proto3", reflect.TypeOf(int64(0))},
		}},
		{types.Params{}, map[string]fieldContract{
			"MaxActionBytes":             {"varint,1,opt,name=max_action_bytes,json=maxActionBytes,proto3", reflect.TypeOf(uint64(0))},
			"AgentRegistrationFee":       {"bytes,2,opt,name=agent_registration_fee,json=agentRegistrationFee,proto3", reflect.TypeOf(types.DefaultParams().AgentRegistrationFee)},
			"PolicyRotationDelayBlocks":  {"varint,3,opt,name=policy_rotation_delay_blocks,json=policyRotationDelayBlocks,proto3", reflect.TypeOf(uint64(0))},
			"FeedbackFee":                {"bytes,4,opt,name=feedback_fee,json=feedbackFee,proto3", reflect.TypeOf(types.DefaultParams().FeedbackFee)},
			"FeedbackTagMaxBytes":        {"varint,5,opt,name=feedback_tag_max_bytes,json=feedbackTagMaxBytes,proto3", reflect.TypeOf(uint64(0))},
			"ValidationRequestFee":       {"bytes,6,opt,name=validation_request_fee,json=validationRequestFee,proto3", reflect.TypeOf(types.DefaultParams().ValidationRequestFee)},
			"ValidationTagMaxBytes":      {"varint,7,opt,name=validation_tag_max_bytes,json=validationTagMaxBytes,proto3", reflect.TypeOf(uint64(0))},
			"ValidationUriMaxBytes":      {"varint,8,opt,name=validation_uri_max_bytes,json=validationUriMaxBytes,proto3", reflect.TypeOf(uint64(0))},
			"SpendRecipientAllowlistMax": {"varint,9,opt,name=spend_recipient_allowlist_max,json=spendRecipientAllowlistMax,proto3", reflect.TypeOf(uint64(0))},
			"ValidationMaxResponsesPerRequest": {
				"varint,10,opt,name=validation_max_responses_per_request,json=validationMaxResponsesPerRequest,proto3",
				reflect.TypeOf(uint64(0)),
			},
			"AgentLivenessWindowBlocks": {
				"varint,11,opt,name=agent_liveness_window_blocks,json=agentLivenessWindowBlocks,proto3",
				reflect.TypeOf(uint64(0)),
			},
			"MaxTransferDeadlineHorizonBlocks": {
				"varint,12,opt,name=max_transfer_deadline_horizon_blocks,json=maxTransferDeadlineHorizonBlocks,proto3",
				reflect.TypeOf(uint64(0)),
			},
			"MaxSettleBatchSize": {
				"varint,13,opt,name=max_settle_batch_size,json=maxSettleBatchSize,proto3",
				reflect.TypeOf(uint64(0)),
			},
			"ReputationRetentionPerBlock": {
				"bytes,14,opt,name=reputation_retention_per_block,json=reputationRetentionPerBlock,proto3,customtype=cosmossdk.io/math.LegacyDec",
				reflect.TypeOf(math.LegacyDec{}),
			},
		}},
		{types.ActionLogEntry{}, map[string]fieldContract{
			"AgentId":     {"bytes,1,opt,name=agent_id,json=agentId,proto3", reflect.TypeOf("")},
			"Seq":         {"varint,2,opt,name=seq,proto3", reflect.TypeOf(uint64(0))},
			"Payload":     {"bytes,3,opt,name=payload,proto3", reflect.TypeOf([]byte(nil))},
			"PayloadHash": {"bytes,4,opt,name=payload_hash,json=payloadHash,proto3", reflect.TypeOf([]byte(nil))},
			"Height":      {"varint,5,opt,name=height,proto3", reflect.TypeOf(int64(0))},
			"Time":        {"bytes,6,opt,name=time,proto3,stdtime", reflect.TypeOf(time.Time{})},
		}},
		{types.EventRegisterAgent{}, map[string]fieldContract{
			"AgentId":     {"bytes,1,opt,name=agent_id,json=agentId,proto3", reflect.TypeOf("")},
			"Owner":       {"bytes,2,opt,name=owner,proto3", reflect.TypeOf("")},
			"Fingerprint": {"bytes,3,opt,name=fingerprint,proto3", reflect.TypeOf("")},
		}},
		{types.EventDeactivateAgent{}, map[string]fieldContract{
			"AgentId": {"bytes,1,opt,name=agent_id,json=agentId,proto3", reflect.TypeOf("")},
			"Owner":   {"bytes,2,opt,name=owner,proto3", reflect.TypeOf("")},
		}},
		{types.EventUpdateAgentPolicy{}, map[string]fieldContract{
			"AgentId":          {"bytes,1,opt,name=agent_id,json=agentId,proto3", reflect.TypeOf("")},
			"ActivationHeight": {"varint,2,opt,name=activation_height,json=activationHeight,proto3", reflect.TypeOf(int64(0))},
		}},
	}

	for _, test := range tests {
		t.Run(reflect.TypeOf(test.message).Name(), func(t *testing.T) {
			typ := reflect.TypeOf(test.message)
			require.Len(t, test.fields, typ.NumField())
			for name, contract := range test.fields {
				field, found := typ.FieldByName(name)
				require.True(t, found, name)
				require.Equal(t, contract.protobufTag, field.Tag.Get("protobuf"), name)
				require.Equal(t, contract.goType, field.Type, name)
			}
		})
	}
}

func TestAgentProtoRoundTripCompatibility(t *testing.T) {
	policy := tee.Policy{
		GcpRootCertPem:  "cert",
		PolicyValues:    `{"key":"value"}`,
		PolicyQuery:     "data.agent.allow",
		PolicyStructure: "package agent",
	}
	tests := []struct {
		message proto.Message
		decoded proto.Message
	}{
		{&types.Agent{
			Id: "agent-1", Policy: policy, Active: true, ActionSeq: 7,
			Owner: "dym1owner", PendingPolicy: &policy, PendingPolicyHeight: 42,
		}, &types.Agent{}},
		{&types.Params{
			MaxActionBytes: 1024, AgentRegistrationFee: sdk.NewInt64Coin("adym", 12),
			PolicyRotationDelayBlocks: 99, FeedbackFee: sdk.NewInt64Coin("adym", 34),
			FeedbackTagMaxBytes:  56,
			ValidationRequestFee: sdk.NewInt64Coin("adym", 78), ValidationTagMaxBytes: 32, ValidationUriMaxBytes: 512,
			ValidationMaxResponsesPerRequest: 8, AgentLivenessWindowBlocks: 100, MaxTransferDeadlineHorizonBlocks: 7200, MaxSettleBatchSize: 32,
			ReputationRetentionPerBlock: math.LegacyNewDecWithPrec(999, 3),
		}, &types.Params{}},
		{&types.ActionLogEntry{
			AgentId: "agent-1", Seq: 7, Payload: []byte("payload"),
			PayloadHash: []byte("hash"), Height: 42,
			Time: time.Date(2026, time.July, 14, 12, 34, 56, 789, time.UTC),
		}, &types.ActionLogEntry{}},
		{&types.EventRegisterAgent{
			AgentId: "agent-1", Owner: "dym1owner", Fingerprint: "fingerprint",
		}, &types.EventRegisterAgent{}},
		{&types.EventDeactivateAgent{AgentId: "agent-1", Owner: "dym1owner"}, &types.EventDeactivateAgent{}},
		{&types.EventUpdateAgentPolicy{AgentId: "agent-1", ActivationHeight: 42}, &types.EventUpdateAgentPolicy{}},
	}

	for _, test := range tests {
		t.Run(reflect.TypeOf(test.message).Elem().Name(), func(t *testing.T) {
			bz, err := proto.Marshal(test.message)
			require.NoError(t, err)

			require.NoError(t, proto.Unmarshal(bz, test.decoded))
			require.Equal(t, test.message, test.decoded)
		})
	}
}

type fieldContract struct {
	protobufTag string
	goType      reflect.Type
}

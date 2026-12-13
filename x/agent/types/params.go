package types

import (
	"fmt"

	commontypes "github.com/dymensionxyz/dymension/v3/x/common/types"
)

// DefaultMaxActionBytes caps the size of a single agent action payload.
const DefaultMaxActionBytes = 100_000

// DefaultPolicyRotationDelayBlocks is ~7 days at 6s blocks.
const DefaultPolicyRotationDelayBlocks = 100_800

// DefaultFeedbackTagMaxBytes caps the byte length of a feedback dimension tag.
const DefaultFeedbackTagMaxBytes = 32

// DefaultSpendRecipientAllowlistMax bounds per-agent recipient policy state.
const DefaultSpendRecipientAllowlistMax = 50

// DefaultValidationTagMaxBytes caps validation response tags.
const DefaultValidationTagMaxBytes = 32

// DefaultValidationUriMaxBytes caps validation request and response URIs.
const DefaultValidationUriMaxBytes = 512

// DefaultValidationMaxResponsesPerRequest bounds responses per validation request.
const DefaultValidationMaxResponsesPerRequest = 8

// DefaultAgentLivenessWindowBlocks disables the liveness requirement.
// Governance can enable it, e.g. 100_800 blocks (~7 days at 6s blocks).
const DefaultAgentLivenessWindowBlocks = 0

// DefaultMaxTransferDeadlineHorizonBlocks is ~12h at 6s blocks. It is only a
// safety clamp against a buggy enclave signing an effectively unbounded
// deadline; enclaves are expected to sign far tighter ones.
const DefaultMaxTransferDeadlineHorizonBlocks = 7200

// DefaultMaxSettleBatchSize bounds the vouchers settled by one batch tx.
const DefaultMaxSettleBatchSize = 32

// DefaultValidationBountyExpiryBlocks is ~7 days at 6s blocks.
const DefaultValidationBountyExpiryBlocks = 100_800

func DefaultParams() Params {
	return Params{
		AgentRegistrationFee:             commontypes.DYMCoin,
		MaxActionBytes:                   DefaultMaxActionBytes,
		PolicyRotationDelayBlocks:        DefaultPolicyRotationDelayBlocks,
		FeedbackFee:                      commontypes.DYMCoin,
		FeedbackTagMaxBytes:              DefaultFeedbackTagMaxBytes,
		ValidationRequestFee:             commontypes.DYMCoin,
		ValidationTagMaxBytes:            DefaultValidationTagMaxBytes,
		ValidationUriMaxBytes:            DefaultValidationUriMaxBytes,
		SpendRecipientAllowlistMax:       DefaultSpendRecipientAllowlistMax,
		ValidationMaxResponsesPerRequest: DefaultValidationMaxResponsesPerRequest,
		AgentLivenessWindowBlocks:        DefaultAgentLivenessWindowBlocks,
		MaxTransferDeadlineHorizonBlocks: DefaultMaxTransferDeadlineHorizonBlocks,
		MaxSettleBatchSize:               DefaultMaxSettleBatchSize,
		ValidationBountyExpiryBlocks:     DefaultValidationBountyExpiryBlocks,
	}
}

func (p Params) Validate() error {
	if err := p.AgentRegistrationFee.Validate(); err != nil {
		return fmt.Errorf("agent registration fee: %w", err)
	}
	if p.MaxActionBytes == 0 {
		return fmt.Errorf("max action bytes must be positive")
	}
	if p.PolicyRotationDelayBlocks == 0 {
		return fmt.Errorf("policy rotation delay blocks must be positive")
	}
	if err := p.FeedbackFee.Validate(); err != nil {
		return fmt.Errorf("feedback fee: %w", err)
	}
	if p.FeedbackTagMaxBytes == 0 {
		return fmt.Errorf("feedback tag max bytes must be positive")
	}
	if p.SpendRecipientAllowlistMax == 0 {
		return fmt.Errorf("spend recipient allowlist max must be positive")
	}
	if err := p.ValidationRequestFee.Validate(); err != nil {
		return fmt.Errorf("validation request fee: %w", err)
	}
	if p.ValidationTagMaxBytes == 0 {
		return fmt.Errorf("validation tag max bytes must be positive")
	}
	if p.ValidationUriMaxBytes == 0 {
		return fmt.Errorf("validation uri max bytes must be positive")
	}
	if p.MaxTransferDeadlineHorizonBlocks == 0 {
		return fmt.Errorf("max transfer deadline horizon blocks must be positive")
	}
	if p.MaxSettleBatchSize == 0 {
		return fmt.Errorf("max settle batch size must be positive")
	}
	if p.ValidationBountyExpiryBlocks == 0 {
		return fmt.Errorf("validation bounty expiry blocks must be positive")
	}
	return nil
}

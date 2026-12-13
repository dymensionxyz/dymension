package types

import (
	"fmt"

	"cosmossdk.io/math"
	"gopkg.in/yaml.v2"
)

const (
	defaultEpochIdentifier = "hour"
	defaultTimeoutFee      = "0.0015"
	defaultErrAckFee       = "0.0015"

	// MaxReputationScore is the top of x/agent's fixed-point average score
	// scale (10000 = 100.00%).
	MaxReputationScore = 10000

	defaultReputationWeightFloor   = 2000
	defaultReputationBaselineScore = 5000
	maxReputationWeightFloor       = 100000
)

// NewParams creates a new Params instance
func NewParams(epochIdentifier string, timeoutFee math.LegacyDec, errAckFee math.LegacyDec) Params {
	return Params{
		EpochIdentifier: epochIdentifier,
		TimeoutFee:      timeoutFee,
		ErrackFee:       errAckFee,
	}
}

// DefaultParams returns a default set of parameters
func DefaultParams() Params {
	p := NewParams(defaultEpochIdentifier, math.LegacyMustNewDecFromStr(defaultTimeoutFee), math.LegacyMustNewDecFromStr(defaultErrAckFee))
	p.ReputationWeightingEnabled = false
	p.ReputationWeightFloor = defaultReputationWeightFloor
	p.ReputationBaselineScore = defaultReputationBaselineScore
	return p
}

// Validate validates the set of params
func (p Params) ValidateBasic() error {
	if err := validateEpochIdentifier(p.EpochIdentifier); err != nil {
		return fmt.Errorf("epoch identifier: %w", err)
	}
	if err := validateTimeoutFee(p.TimeoutFee); err != nil {
		return fmt.Errorf("timeout fee: %w", err)
	}
	if err := validateErrAckFee(p.ErrackFee); err != nil {
		return fmt.Errorf("error acknowledgement fee: %w", err)
	}
	if p.ReputationBaselineScore > MaxReputationScore {
		return fmt.Errorf("reputation baseline score: must be at most %d: got %d", MaxReputationScore, p.ReputationBaselineScore)
	}
	if p.ReputationWeightFloor > maxReputationWeightFloor {
		return fmt.Errorf("reputation weight floor: must be at most %d: got %d", maxReputationWeightFloor, p.ReputationWeightFloor)
	}
	return nil
}

// String implements the Stringer interface.
func (p Params) String() string {
	out, _ := yaml.Marshal(p)
	return string(out)
}

func validateEpochIdentifier(v string) error {
	if len(v) == 0 {
		return fmt.Errorf("epoch identifier cannot be empty")
	}
	return nil
}

func validateTimeoutFee(v math.LegacyDec) error {
	if v.IsNil() {
		return fmt.Errorf("invalid global pool params: %+v", v)
	}
	if v.IsNegative() {
		return ErrNegativeFee
	}

	if v.GTE(math.LegacyOneDec()) {
		return ErrFeeTooHigh
	}

	return nil
}

func validateErrAckFee(v math.LegacyDec) error {
	if v.IsNil() {
		return fmt.Errorf("invalid global pool params: %+v", v)
	}
	if v.IsNegative() {
		return ErrNegativeFee
	}

	if v.GTE(math.LegacyOneDec()) {
		return ErrFeeTooHigh
	}

	return nil
}

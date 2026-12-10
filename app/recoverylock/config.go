package recoverylock

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cosmos/cosmos-sdk/types/bech32"
)

const ChainID = "dymension_1100-1"

const addressPrefix = "dym"

//go:embed params.json
var paramsFile []byte

//go:embed listed.txt
var listedFile []byte

type manifest struct {
	ActivationHeight int64    `json:"activation_height"`
	ExpiryTime       int64    `json:"expiry_time"`
	RecoveryAddress  string   `json:"recovery_address"`
	FeePayers        []string `json:"fee_payers"`
	ListCount        int      `json:"list_count"`
	ListSHA256       string   `json:"list_sha256"`
	TestValues       bool     `json:"test_values"`
}

var manifestKeys = []string{
	"activation_height", "expiry_time", "fee_payers", "list_count",
	"list_sha256", "recovery_address", "test_values",
}

type Config struct {
	height   int64
	expiry   int64
	listed   map[string]struct{}
	recovery string
	payers   map[string]struct{}
}

// MustConfig loads the production configuration for Dymension mainnet.
func MustConfig(chainID string) *Config {
	if chainID != ChainID {
		return nil
	}
	if cfg := testConfig(); cfg != nil {
		return cfg
	}
	cfg, err := parseManifest(paramsFile, listedFile, false)
	if err != nil {
		panic(fmt.Errorf("recovery lock configuration for %s: %w", chainID, err))
	}
	return cfg
}

func parseManifest(raw, list []byte, allowTest bool) (*Config, error) {
	doc, err := strictJSON(raw)
	if err != nil {
		return nil, err
	}
	fields, ok := doc.(map[string]any)
	if !ok || !slices.Equal(slices.Sorted(maps.Keys(fields)), manifestKeys) {
		return nil, errors.New("invalid recovery manifest fields")
	}
	for _, name := range manifestKeys {
		if fields[name] == nil || fields[name] == "SET_BEFORE_TAG" {
			return nil, fmt.Errorf("recovery manifest field %q must be set", name)
		}
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m.TestValues && !allowTest {
		return nil, errors.New("test manifest values are not allowed")
	}
	if m.ActivationHeight <= 0 || m.ExpiryTime <= 0 {
		return nil, errors.New("activation height and expiry time must be positive")
	}
	if len(m.FeePayers) < 2 || len(m.FeePayers) > 16 {
		return nil, errors.New("expected between 2 and 16 fee payers")
	}
	sum := sha256.Sum256(list)
	if hex.EncodeToString(sum[:]) != m.ListSHA256 {
		return nil, errors.New("listed account checksum mismatch")
	}
	lines := strings.Split(strings.TrimSuffix(string(list), "\n"), "\n")
	if len(lines) != m.ListCount || m.ListCount < 1 {
		return nil, errors.New("listed account count mismatch")
	}
	recovery, err := decodeAddress(m.RecoveryAddress)
	if err != nil {
		return nil, fmt.Errorf("recovery address: %w", err)
	}
	cfg := &Config{
		height: m.ActivationHeight, expiry: m.ExpiryTime, recovery: recovery,
		listed: make(map[string]struct{}, len(lines)),
		payers: make(map[string]struct{}, len(m.FeePayers)),
	}
	for _, line := range lines {
		addr, err := decodeAddress(line)
		if err != nil {
			return nil, fmt.Errorf("listed account: %w", err)
		}
		if _, exists := cfg.listed[addr]; exists || addr == recovery {
			return nil, errors.New("duplicate or conflicting listed account")
		}
		cfg.listed[addr] = struct{}{}
	}
	for _, line := range m.FeePayers {
		addr, err := decodeAddress(line)
		if err != nil {
			return nil, fmt.Errorf("fee payer: %w", err)
		}
		_, listed := cfg.listed[addr]
		_, duplicate := cfg.payers[addr]
		if listed || duplicate || addr == recovery {
			return nil, errors.New("duplicate or conflicting fee payer")
		}
		cfg.payers[addr] = struct{}{}
	}
	return cfg, nil
}

func decodeAddress(value string) (string, error) {
	prefix, addr, err := bech32.DecodeAndConvert(value)
	if err != nil {
		return "", err
	}
	if prefix != addressPrefix || len(addr) != 20 || value != strings.ToLower(value) {
		return "", errors.New("expected a canonical Dymension account address")
	}
	return string(addr), nil
}

package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dymensionxyz/dymension/v3/x/agent/types"
)

// TestNonceBindsChainID pins chain-id as the domain separator: the same
// (agent, payload, seq) token must not verify under another chain-id, for every
// token family.
func TestNonceBindsChainID(t *testing.T) {
	payload := []byte("payload")
	for name, nonce := range map[string]func(chainID, agentID string, payload []byte, seq uint64) string{
		"action":     types.ActionNonce,
		"transfer":   types.TransferNonce,
		"validation": types.ValidationNonce,
	} {
		t.Run(name, func(t *testing.T) {
			mainnet := nonce("dymension_1100-1", "bot", payload, 5)
			require.Equal(t, mainnet, nonce("dymension_1100-1", "bot", payload, 5))
			require.NotEqual(t, mainnet, nonce("dymension_3405-1", "bot", payload, 5))
			require.NotEqual(t, mainnet, nonce("dymension_1100-2", "bot", payload, 5))
			require.NotEqual(t, mainnet, nonce("", "bot", payload, 5))
			require.Len(t, nonce("", "bot", payload, 5), 64)
		})
	}
}

// TestNonceChainIDAgentIDBoundary checks the length prefix: moving bytes
// between the adjacent variable-length chain-id and agent-id must change the
// nonce, or a token for one (chain, agent) pair would verify for another.
func TestNonceChainIDAgentIDBoundary(t *testing.T) {
	payload := []byte("payload")
	require.NotEqual(t,
		types.ActionNonce("dymension_1100-1", "bot", payload, 5),
		types.ActionNonce("dymension_1100-1b", "ot", payload, 5),
	)
	require.NotEqual(t,
		types.ActionNonce("", "dymension_1100-1bot", payload, 5),
		types.ActionNonce("dymension_1100-1", "bot", payload, 5),
	)
}

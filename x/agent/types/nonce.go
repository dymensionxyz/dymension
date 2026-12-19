package types

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"

	"cosmossdk.io/math"
)

// Nonce domain tags. Actions, transfers and verdicts share one action_seq counter, so
// without domain separation a token minted for a pending transfer could be
// replayed by any observer as a plain action at the same seq — advancing the
// counter and killing the enclave-authorized payment. The tag makes the
// nonce spaces disjoint: a token only verifies for the message type it was
// minted for.
//
// 0x02 was the transfer domain before transfers carried a deadline. It is
// retired, not reused: the deadline layout is the legacy layout with eight
// bytes inserted before the arbitrary-byte memo, so every new payload also
// parses as a legacy one. A legacy token whose memo began with those bytes
// would otherwise authorize a deadline its signer never chose.
const (
	nonceDomainAction           byte = 0x01
	nonceDomainValidation       byte = 0x03
	nonceDomainDeadlineTransfer byte = 0x04
)

// ActionNonce derives the per-action nonce that binds an attestation token to
// a specific (chain, agent, payload, sequence). The byte layout mirrors
// x/rollapp/types.TEENonce.Hash: raw byte fields and fixed-width big-endian
// integers concatenated, then sha256'd. The agent echoes this nonce back as a
// token claim, which the rego policy checks.
//
// Replay protection is structural: actionSeq advances after each successful
// action, so a re-submitted (payload, token) re-derives a different nonce that
// no longer matches the token's claim, and the verifier rejects it.
func ActionNonce(chainID, agentID string, payload []byte, actionSeq uint64) string {
	return attestNonce(nonceDomainAction, chainID, agentID, payload, actionSeq)
}

// TransferNonce is ActionNonce in the transfer domain: same layout, disjoint
// nonce space (see the domain tag comment above).
func TransferNonce(chainID, agentID string, payload []byte, actionSeq uint64) string {
	return attestNonce(nonceDomainDeadlineTransfer, chainID, agentID, payload, actionSeq)
}

// attestNonce hashes len(chainID) ‖ chainID ‖ agentID ‖ sha256(payload) ‖ seq ‖
// domain. chainID is the domain separator: without it a token is a bearer
// credential that verifies on every chain (e.g. testnet and mainnet) where an
// agent with the same id, policy and seq exists. It only separates chains with
// distinct ids: a fork isolates tokens from the original chain only if it
// adopts a new chain-id, since two branches that keep the same id derive
// identical nonces. It is ctx.ChainID() rather than a param so a fork that
// does rotate its id needs no param change to stop old tokens. chainID is
// length-prefixed because agentID is also
// variable-length; agentID needs no prefix since the suffix after it is
// fixed-width (32+8+1).
func attestNonce(domain byte, chainID, agentID string, payload []byte, actionSeq uint64) string {
	payloadHash := sha256.Sum256(payload)

	buf := binary.BigEndian.AppendUint64(nil, uint64(len(chainID)))
	buf = append(buf, chainID...)
	buf = append(buf, agentID...)
	buf = append(buf, payloadHash[:]...)

	seq := make([]byte, 8)
	binary.BigEndian.PutUint64(seq, actionSeq)
	buf = append(buf, seq...)
	buf = append(buf, domain)

	hash := sha256.Sum256(buf)
	return hex.EncodeToString(hash[:])
}

// AttestedTransferBytes is the canonical payload an attested transfer's nonce
// commits to, so the enclave attests to this exact recipient, denom, amount
// and deadline rather than an opaque blob. The string fields are
// NUL-separated: 0x00 cannot appear in a bech32 address, a denom or a decimal
// string. The deadline is fixed-width and sits before the terminal memo, so
// the encoding stays unambiguous even though the memo may hold any bytes.
// TransferDeadlineBytes is the width of the deadline in AttestedTransferBytes.
const TransferDeadlineBytes = 8

func AttestedTransferBytes(recipient, spendDenom string, amount math.Int, deadlineHeight uint64, memo []byte) []byte {
	buf := make([]byte, 0, len(recipient)+len(spendDenom)+len(memo)+32)
	buf = append(buf, recipient...)
	buf = append(buf, 0x00)
	buf = append(buf, spendDenom...)
	buf = append(buf, 0x00)
	buf = append(buf, amount.String()...)
	buf = append(buf, 0x00)
	buf = binary.BigEndian.AppendUint64(buf, deadlineHeight)
	buf = append(buf, memo...)
	return buf
}

// ValidationNonce isolates verdict tokens from actions and transfers sharing
// the validator's action sequence.
func ValidationNonce(chainID, validatorID string, payload []byte, actionSeq uint64) string {
	return attestNonce(nonceDomainValidation, chainID, validatorID, payload, actionSeq)
}

// AttestedValidationBytes binds the entire verdict. After the 32-byte request
// hash and big-endian uint32 response, each variable field (response hash,
// URI, tag) has a big-endian uint64 byte length. Lengths preserve the distinction
// between absent and zero hashes and prevent embedded NULs from shifting fields.
// A length-prefixed subject ID and uint64 evidence sequence follow, binding the
// subject even if the enclave signs before the on-chain request is created.
func AttestedValidationBytes(requestHash []byte, response uint32, responseHash []byte, responseUri, tag, subjectID string, evidenceSeq uint64) []byte {
	buf := append([]byte(nil), requestHash...)
	buf = binary.BigEndian.AppendUint32(buf, response)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(responseHash)))
	buf = append(buf, responseHash...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(responseUri)))
	buf = append(buf, responseUri...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(tag)))
	buf = append(buf, tag...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(subjectID)))
	buf = append(buf, subjectID...)
	return binary.BigEndian.AppendUint64(buf, evidenceSeq)
}

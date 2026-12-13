package types

import (
	"github.com/cosmos/cosmos-sdk/client"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	gogoproto "github.com/cosmos/gogoproto/proto"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	settleBatchVouchersField = 3
	txRawBodyBytesField      = 1
	anyTypeURLField          = 1
	anyValueField            = 2

	// ScanRecursionLimit matches the limit the SDK's unknown-field check
	// (codec/unknownproto) applies to the same bytes, so the scan rejects
	// nothing that decoding would accept.
	ScanRecursionLimit = 10_000
)

// Literal names: gogoproto.MessageName is empty during package var
// initialization, before the generated init registers the types.
const (
	SettleBatchMsgName protoreflect.FullName = "dymensionxyz.dymension.agent.MsgSettleAttestedTransferBatch"
	anyName            protoreflect.FullName = "google.protobuf.Any"
	txBodyName         protoreflect.FullName = "cosmos.tx.v1beta1.TxBody"
)

// settleBatchBoundedTxConfig is a TxConfig whose binary decoder enforces
// MaxSettleBatchVouchers before decoding. Generated Unmarshal materializes
// every repeated element before ValidateBasic can count them, and the SDK
// unpacks messages through gogo's reflection decoder, which skips any
// hand-written Unmarshal, so the ceiling is enforced on the raw bytes instead.
// Every entry point that decodes untrusted tx bytes (BaseApp, the tx gRPC
// service) must use a config wrapped by NewSettleBatchBoundedTxConfig.
type settleBatchBoundedTxConfig struct {
	client.TxConfig
	registry codectypes.InterfaceRegistry
}

func NewSettleBatchBoundedTxConfig(cfg client.TxConfig, registry codectypes.InterfaceRegistry) client.TxConfig {
	return settleBatchBoundedTxConfig{TxConfig: cfg, registry: registry}
}

func (c settleBatchBoundedTxConfig) TxDecoder() sdk.TxDecoder {
	next := c.TxConfig.TxDecoder()
	return func(txBytes []byte) (sdk.Tx, error) {
		if err := RejectOversizedSettleBatches(c.registry, txBytes); err != nil {
			return nil, sdkerrors.ErrTxDecode.Wrap(err.Error())
		}
		return next(txBytes)
	}
}

// RejectOversizedSettleBatches scans an encoded TxRaw without allocating
// messages and errors if any MsgSettleAttestedTransferBatch in its body,
// including ones nested in Any fields of other messages, carries more than
// MaxSettleBatchVouchers vouchers, or if nesting exceeds ScanRecursionLimit.
// Any type URLs resolve only through registry, i.e. accepted types. Other
// malformed bytes are left to the real decoder to reject.
func RejectOversizedSettleBatches(registry codectypes.InterfaceRegistry, txBytes []byte) error {
	body, ok := bytesField(txBytes, txRawBodyBytesField)
	if !ok {
		return nil
	}
	md, ok := descriptorByName(txBodyName)
	if !ok {
		return nil
	}
	s := scanner{registry: registry}
	return s.message(md, body, ScanRecursionLimit)
}

type scanner struct {
	registry codectypes.InterfaceRegistry
}

// message scans b as md. budget is the remaining nesting allowance, spent
// exactly as unknownproto spends it: one per nested non-empty message, with an
// Any's value counted at the Any's own level.
func (s scanner) message(md protoreflect.MessageDescriptor, b []byte, budget int) error {
	if len(b) == 0 {
		return nil
	}
	if budget <= 0 {
		return gerrc.ErrInvalidArgument.Wrap("tx nesting exceeds recursion limit")
	}
	if md.FullName() == anyName {
		return s.any(b, budget)
	}
	isBatch := md.FullName() == SettleBatchMsgName
	vouchers := 0
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil
		}
		b = b[n:]
		if typ != protowire.BytesType {
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return nil
			}
			b = b[n:]
			continue
		}
		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return nil
		}
		b = b[n:]
		if isBatch && num == settleBatchVouchersField {
			vouchers++
			if vouchers > MaxSettleBatchVouchers {
				return gerrc.ErrInvalidArgument.Wrapf("settle batch vouchers exceed %d", MaxSettleBatchVouchers)
			}
			continue
		}
		fd := md.Fields().ByNumber(num)
		if fd == nil || fd.Kind() != protoreflect.MessageKind {
			continue
		}
		if err := s.message(fd.Message(), v, budget-1); err != nil {
			return err
		}
	}
	return nil
}

func (s scanner) any(b []byte, budget int) error {
	typeURL, ok := bytesField(b, anyTypeURLField)
	if !ok {
		return nil
	}
	value, _ := bytesField(b, anyValueField)
	msg, err := s.registry.Resolve(string(typeURL))
	if err != nil {
		return nil
	}
	md, ok := descriptorByName(protoreflect.FullName(gogoproto.MessageName(msg)))
	if !ok {
		return nil
	}
	return s.message(md, value, budget)
}

// bytesField returns the last occurrence of a length-delimited field, which
// is the value proto decoding keeps for a singular field.
func bytesField(b []byte, field protowire.Number) ([]byte, bool) {
	var out []byte
	found := false
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, found
		}
		b = b[n:]
		if num == field && typ == protowire.BytesType {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return out, found
			}
			out, found = v, true
			b = b[n:]
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return out, found
		}
		b = b[n:]
	}
	return out, found
}

func descriptorByName(name protoreflect.FullName) (protoreflect.MessageDescriptor, bool) {
	d, err := gogoproto.HybridResolver.FindDescriptorByName(name)
	if err != nil {
		return nil, false
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	return md, ok
}

package types

import (
	"strings"

	errorsmod "cosmossdk.io/errors"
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
)

// Literal names: gogoproto.MessageName is empty during package var
// initialization, before the generated init registers the types.
const (
	SettleBatchMsgName protoreflect.FullName = "dymensionxyz.dymension.agent.MsgSettleAttestedTransferBatch"
	anyName            protoreflect.FullName = "google.protobuf.Any"
	txBodyName         protoreflect.FullName = "cosmos.tx.v1beta1.TxBody"
)

// NewSettleBatchBoundedTxDecoder rejects a tx carrying a
// MsgSettleAttestedTransferBatch with more than MaxSettleBatchVouchers
// vouchers before next decodes it. The generated Unmarshal materializes every
// repeated element before ValidateBasic can count them, and a guard inside
// generated code would not survive regeneration, so the ceiling is enforced on
// the raw bytes instead.
func NewSettleBatchBoundedTxDecoder(next sdk.TxDecoder) sdk.TxDecoder {
	return func(txBytes []byte) (sdk.Tx, error) {
		if err := RejectOversizedSettleBatches(txBytes); err != nil {
			return nil, errorsmod.Wrap(sdkerrors.ErrTxDecode, err.Error())
		}
		return next(txBytes)
	}
}

// RejectOversizedSettleBatches scans an encoded TxRaw without allocating
// messages and errors if any MsgSettleAttestedTransferBatch in its body,
// including ones nested in Any fields of other messages, carries more than
// MaxSettleBatchVouchers vouchers. Malformed bytes are left to the real
// decoder to reject.
func RejectOversizedSettleBatches(txBytes []byte) error {
	body, ok := bytesField(txBytes, txRawBodyBytesField)
	if !ok {
		return nil
	}
	md, ok := resolveMessage(txBodyName)
	if !ok {
		return nil
	}
	return scanMessage(md, body, 0)
}

func scanMessage(md protoreflect.MessageDescriptor, b []byte, anyDepth int) error {
	if md.FullName() == anyName {
		return scanAny(b, anyDepth)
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
		if err := scanMessage(fd.Message(), v, anyDepth); err != nil {
			return err
		}
	}
	return nil
}

// scanAny descends into an Any's value. Past the SDK's own Any unpacking
// depth limit the decoder rejects the tx anyway, so scanning stops there.
func scanAny(b []byte, anyDepth int) error {
	if anyDepth >= codectypes.MaxUnpackAnyRecursionDepth {
		return nil
	}
	typeURL, okURL := bytesField(b, anyTypeURLField)
	value, _ := bytesField(b, anyValueField)
	if !okURL {
		return nil
	}
	url := string(typeURL)
	md, ok := resolveMessage(protoreflect.FullName(url[strings.LastIndexByte(url, '/')+1:]))
	if !ok {
		return nil
	}
	return scanMessage(md, value, anyDepth+1)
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

func resolveMessage(name protoreflect.FullName) (protoreflect.MessageDescriptor, bool) {
	d, err := gogoproto.HybridResolver.FindDescriptorByName(name)
	if err != nil {
		return nil, false
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	return md, ok
}

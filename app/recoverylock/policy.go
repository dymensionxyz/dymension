package recoverylock

import (
	"context"
	"fmt"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	lockuptypes "github.com/dymensionxyz/dymension/v3/x/lockup/types"
	sponsorshiptypes "github.com/dymensionxyz/dymension/v3/x/sponsorship/types"
	evmtypes "github.com/evmos/ethermint/x/evm/types"
)

type withdrawKeeper interface {
	GetDelegatorWithdrawAddr(context.Context, sdk.AccAddress) (sdk.AccAddress, error)
}

type Lock struct {
	cfg      *Config
	codec    codec.Codec
	distr    withdrawKeeper
	names    namePositions
	rollapps rollappPositions
}

func New(cfg *Config, cdc codec.Codec, distr withdrawKeeper) *Lock {
	return &Lock{cfg: cfg, codec: cdc, distr: distr}
}

func (l *Lock) active(ctx sdk.Context) bool {
	return l.cfg != nil && ctx.ChainID() == ChainID && ctx.BlockHeight() >= l.cfg.height &&
		(ctx.BlockTime().IsZero() || ctx.BlockTime().Unix() < l.cfg.expiry)
}

func (l *Lock) listed(addr []byte) bool {
	_, ok := l.cfg.listed[string(addr)]
	return ok
}

func refused(reason string) error {
	return fmt.Errorf("recovery lock: %s", reason)
}

type directMessagesKey struct{}

// CosmosAnte checks the recovery policy before the fee deduction decorator.
// The standard ante handler verifies the transaction's listed and payer signatures.
func (l *Lock) CosmosAnte(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if !l.active(ctx) || len(tx.GetMsgs()) == 0 {
		return next(ctx, tx, simulate)
	}

	var direct map[sdk.Msg]struct{}
	for _, msg := range tx.GetMsgs() {
		listed, err := l.checkMessage(ctx, msg, 0)
		if err != nil {
			return ctx, err
		}
		if listed {
			if direct == nil {
				direct = make(map[sdk.Msg]struct{})
			}
			direct[msg] = struct{}{}
		}
	}
	fees, ok := tx.(sdk.FeeTx)
	if !ok {
		return ctx, refused("missing fee information")
	}
	payer, granter := fees.FeePayer(), fees.FeeGranter()
	if l.listed(payer) || l.listed(granter) {
		return ctx, refused("listed accounts cannot pay transaction fees")
	}
	if len(direct) == 0 {
		return next(ctx, tx, simulate)
	}
	if err := l.checkSponsorship(tx, fees, payer, granter); err != nil {
		return ctx, err
	}
	if len(tx.GetMsgs()) > 1 {
		for _, msg := range tx.GetMsgs() {
			_, listed := direct[msg]
			if _, setting := msg.(*distrtypes.MsgSetWithdrawAddress); listed && setting {
				return ctx, refused("setting a withdraw address requires a standalone transaction")
			}
		}
	}
	return next(ctx.WithValue(directMessagesKey{}, direct), tx, simulate)
}

func (l *Lock) checkSponsorship(tx sdk.Tx, fees sdk.FeeTx, payer, granter []byte) error {
	if _, approved := l.cfg.payers[string(payer)]; !approved || len(granter) != 0 {
		return refused("a configured fee payer must co-sign without a fee granter")
	}
	fee := fees.GetFee()
	if len(fee) != 1 || fee[0].Denom != "adym" || !fee[0].IsValid() || !fee[0].IsPositive() {
		return refused("a positive adym fee is required")
	}
	sigTx, ok := tx.(signing.SigVerifiableTx)
	if !ok {
		return refused("transaction does not expose its signers")
	}
	signers, err := sigTx.GetSigners()
	if err != nil {
		return err
	}
	for _, signer := range signers {
		if string(signer) == string(payer) {
			return nil
		}
	}
	return refused("configured fee payer must be a transaction signer")
}

// EthereumAnte runs after Ethereum signature verification and before Ethereum
// gas deduction. Native Ethereum transactions have a single signer.
func (l *Lock) EthereumAnte(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if l.active(ctx) {
		for _, raw := range tx.GetMsgs() {
			msg, ok := raw.(*evmtypes.MsgEthereumTx)
			if !ok {
				return ctx, refused("invalid Ethereum transaction message")
			}
			if l.listed(msg.GetFrom()) {
				return ctx, refused("native Ethereum transactions cannot carry a recovery fee payer")
			}
		}
	}
	return next(ctx, tx, simulate)
}

func (l *Lock) checkMessage(ctx sdk.Context, msg sdk.Msg, depth int) (bool, error) {
	if depth > 32 {
		return false, refused("authz nesting exceeds the policy limit")
	}
	signers, _, err := l.codec.GetMsgV1Signers(msg)
	if err != nil {
		return false, err
	}
	listed := false
	for _, signer := range signers {
		if !l.listed(signer) {
			continue
		}
		listed = true
		if depth != 0 {
			return false, refused("delegated execution involving a listed account is disabled")
		}
		if err := l.checkRule(ctx, msg, signer); err != nil {
			return false, err
		}
	}
	if exec, ok := msg.(*authz.MsgExec); ok {
		msgs, err := exec.GetMessages()
		if err != nil {
			return false, err
		}
		for _, nested := range msgs {
			if _, err := l.checkMessage(ctx, nested, depth+1); err != nil {
				return false, err
			}
		}
	}
	return listed, l.checkPosition(ctx, msg)
}

func (l *Lock) checkRule(ctx sdk.Context, msg sdk.Msg, signer []byte) error {
	switch m := msg.(type) {
	case *banktypes.MsgSend:
		return l.checkDestination(m.ToAddress, "")
	case *distrtypes.MsgSetWithdrawAddress:
		return l.checkDestination(m.WithdrawAddress, string(signer))
	case *stakingtypes.MsgUndelegate, *distrtypes.MsgWithdrawDelegatorReward, *distrtypes.MsgWithdrawValidatorCommission:
		dest, err := l.distr.GetDelegatorWithdrawAddr(ctx, signer)
		if err != nil {
			return err
		}
		if string(dest) != string(signer) && string(dest) != l.cfg.recovery {
			return refused("set the withdraw address to the listed account or recovery address first")
		}
		return nil
	case *authz.MsgRevoke, *lockuptypes.MsgBeginUnlocking, *sponsorshiptypes.MsgClaimRewards:
		return nil
	default:
		return refused(fmt.Sprintf("message %s is disabled for listed accounts", sdk.MsgTypeURL(msg)))
	}
}

func (l *Lock) checkDestination(address, self string) error {
	dest, err := decodeAddress(address)
	if err != nil {
		return err
	}
	if dest == l.cfg.recovery || dest == self {
		return nil
	}
	return refused("destination is outside the recovery policy")
}

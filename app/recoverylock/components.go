package recoverylock

import (
	"context"

	"github.com/cosmos/gogoproto/grpc"

	sdk "github.com/cosmos/cosmos-sdk/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	googlegrpc "google.golang.org/grpc"

	evmtypes "github.com/evmos/ethermint/x/evm/types"
)

type AnteFunc func(sdk.Context, sdk.Tx, bool, sdk.AnteHandler) (sdk.Context, error)

func (f AnteFunc) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if f == nil {
		return next(ctx, tx, simulate)
	}
	return f(ctx, tx, simulate, next)
}

type MsgServer struct {
	grpc.Server
	Lock *Lock
}

func (s MsgServer) RegisterService(desc *googlegrpc.ServiceDesc, server any) {
	if s.Lock.cfg == nil {
		s.Server.RegisterService(desc, server)
		return
	}
	wrapped := *desc
	wrapped.Methods = append([]googlegrpc.MethodDesc(nil), desc.Methods...)
	for i := range wrapped.Methods {
		handler := wrapped.Methods[i].Handler
		wrapped.Methods[i].Handler = func(
			srv any, ctx context.Context, decode func(any) error, interceptor googlegrpc.UnaryServerInterceptor,
		) (any, error) {
			if srv == nil {
				return handler(srv, ctx, decode, interceptor)
			}
			return handler(srv, ctx, decode, func(
				ctx context.Context, req any, info *googlegrpc.UnaryServerInfo, next googlegrpc.UnaryHandler,
			) (any, error) {
				check := func(ctx context.Context, req any) (any, error) {
					return s.Lock.execute(ctx, req, next)
				}
				if interceptor != nil {
					return interceptor(ctx, req, info, check)
				}
				return check(ctx, req)
			})
		}
	}
	s.Server.RegisterService(&wrapped, server)
}

type bankSendKey struct{}

func (l *Lock) execute(goCtx context.Context, req any, next googlegrpc.UnaryHandler) (any, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if !l.active(ctx) {
		return next(goCtx, req)
	}
	msg, ok := req.(sdk.Msg)
	if !ok {
		return nil, refused("unknown message type")
	}
	if eth, ok := msg.(*evmtypes.MsgEthereumTx); ok {
		if l.listed(eth.GetFrom()) {
			return nil, refused("listed Ethereum sender")
		}
		return next(goCtx, req)
	}
	listed, err := l.checkMessage(ctx, msg, 0)
	if err != nil {
		return nil, err
	}
	if !listed {
		return next(goCtx, req)
	}
	direct, _ := ctx.Value(directMessagesKey{}).(map[sdk.Msg]struct{})
	if _, ok := direct[msg]; !ok {
		return nil, refused("listed accounts require a sponsored top-level message")
	}
	if m, ok := msg.(*banktypes.MsgSend); ok {
		from, err := decodeAddress(m.FromAddress)
		if err != nil {
			return nil, err
		}
		goCtx = ctx.WithValue(bankSendKey{}, from)
	}
	return next(goCtx, req)
}

func (l *Lock) RestrictSend(ctx context.Context, from, to sdk.AccAddress, amount sdk.Coins) (sdk.AccAddress, error) {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if !l.active(sdkCtx) || !l.listed(from) {
		return to, nil
	}
	if fee, ok := sdkCtx.Value(bridgingFeeKey{}).(receiveFee); ok &&
		string(from) == fee.from && string(to) == fee.to && len(amount) == 1 && amount[0].Equal(fee.coin) {
		return to, nil
	}
	authorized, _ := sdkCtx.Value(bankSendKey{}).(string)
	if authorized == string(from) && string(to) == l.cfg.recovery {
		return to, nil
	}
	return nil, refused("listed bank debit requires a sponsored recovery send")
}

// Bank checks dependent keeper debits before the SDK mutates balances.
type Bank struct {
	bankkeeper.Keeper
	Lock          *Lock
	ModuleAddress func(string) sdk.AccAddress
}

func (b Bank) SendCoins(ctx context.Context, from, to sdk.AccAddress, amount sdk.Coins) error {
	if _, err := b.Lock.RestrictSend(ctx, from, to, amount); err != nil {
		return err
	}
	return b.Keeper.SendCoins(ctx, from, to, amount)
}

func (b Bank) SendCoinsFromAccountToModule(ctx context.Context, from sdk.AccAddress, module string, amount sdk.Coins) error {
	if b.Lock.active(sdk.UnwrapSDKContext(ctx)) && b.Lock.listed(from) {
		if _, err := b.Lock.RestrictSend(ctx, from, b.ModuleAddress(module), amount); err != nil {
			return err
		}
	}
	return b.Keeper.SendCoinsFromAccountToModule(ctx, from, module, amount)
}

func (b Bank) InputOutputCoins(ctx context.Context, input banktypes.Input, outputs []banktypes.Output) error {
	if b.Lock.active(sdk.UnwrapSDKContext(ctx)) && b.Lock.listedAddress(input.Address) {
		return refused("multi-send from a listed account is disabled")
	}
	return b.Keeper.InputOutputCoins(ctx, input, outputs)
}

func (b Bank) DelegateCoins(ctx context.Context, from, to sdk.AccAddress, amount sdk.Coins) error {
	if b.Lock.active(sdk.UnwrapSDKContext(ctx)) && b.Lock.listed(from) {
		return refused("delegation from a listed account is disabled")
	}
	return b.Keeper.DelegateCoins(ctx, from, to, amount)
}

func (b Bank) DelegateCoinsFromAccountToModule(ctx context.Context, from sdk.AccAddress, module string, amount sdk.Coins) error {
	if b.Lock.active(sdk.UnwrapSDKContext(ctx)) && b.Lock.listed(from) {
		return refused("delegation from a listed account is disabled")
	}
	return b.Keeper.DelegateCoinsFromAccountToModule(ctx, from, module, amount)
}

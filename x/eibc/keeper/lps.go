package keeper

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
	"math/rand/v2"
	"slices"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/dymensionxyz/dymension/v3/x/eibc/types"
	"github.com/dymensionxyz/gerr-cosmos/gerrc"
	"github.com/dymensionxyz/sdk-utils/utils/uevent"
)

var (
	LPsByRollAppDenomPrefix = collections.NewPrefix("lps0")
	LPsByIDPrefix           = collections.NewPrefix("lps1")
	LPsNextIDPrefix         = collections.NewPrefix("lps2")
	LPsByAddrPrefix         = collections.NewPrefix("lps3")
)

type LPs struct {
	// <rollapp,denom,id>
	byRollAppDenom collections.KeySet[collections.Triple[string, string, uint64]]
	// id -> lp
	byID collections.Map[uint64, types.OnDemandLPRecord]
	// <addr,id>
	byAddr collections.KeySet[collections.Pair[string, uint64]]
	nextID collections.Sequence
	// liveness oracle for agent-bound LPs, set after construction (see Keeper.SetAgentKeeper)
	agents types.AgentKeeper
}

func makeLPsStore(sb *collections.SchemaBuilder, cdc codec.BinaryCodec) LPs {
	return LPs{
		byRollAppDenom: collections.NewKeySet(
			sb, LPsByRollAppDenomPrefix, "byRollAppDenom",
			collections.TripleKeyCodec(
				collections.StringKey,
				collections.StringKey,
				collections.Uint64Key,
			)),
		byID: collections.NewMap(
			sb, LPsByIDPrefix, "byID",
			collections.Uint64Key, codec.CollValue[types.OnDemandLPRecord](cdc),
		),
		byAddr: collections.NewKeySet(
			sb, LPsByAddrPrefix, "byAddr",
			collections.PairKeyCodec(
				collections.StringKey,
				collections.Uint64Key,
			),
		),
		nextID: collections.NewSequence(sb, LPsNextIDPrefix, "nextID"),
	}
}

// create a new one
func (s LPs) Create(ctx sdk.Context, lp *types.OnDemandLP) (uint64, error) {
	id, err := s.nextID.Next(ctx)
	if err != nil {
		return 0, errorsmod.Wrap(err, "next id")
	}
	if err := s.Set(ctx, types.OnDemandLPRecord{
		Id:          id,
		Lp:          lp,
		Spent:       math.ZeroInt(),
		WindowSpent: math.ZeroInt(),
	}); err != nil {
		return 0, errorsmod.Wrap(err, "set")
	}
	if err := uevent.EmitTypedEvent(ctx, &types.EventCreatedOnDemandLP{
		Id:        id,
		FundsAddr: lp.FundsAddr,
	}); err != nil {
		return 0, errorsmod.Wrap(err, "event")
	}
	return id, nil
}

func (s LPs) Set(ctx sdk.Context, lp types.OnDemandLPRecord) error {
	err := s.byID.Set(ctx, lp.Id, lp)
	if err != nil {
		return errorsmod.Wrap(err, "set id")
	}
	err = s.byAddr.Set(ctx, collections.Join(lp.Lp.FundsAddr, lp.Id))
	if err != nil {
		return errorsmod.Wrap(err, "set by addr")
	}
	err = s.byRollAppDenom.Set(ctx, collections.Join3(lp.Lp.Rollapp, lp.Lp.Denom, lp.Id))
	if err != nil {
		return errorsmod.Wrap(err, "set by rollapp denom")
	}
	return nil
}

func (s LPs) Get(ctx sdk.Context, id uint64) (*types.OnDemandLPRecord, error) {
	ret, err := s.byID.Get(ctx, id)
	return &ret, err
}

func (s LPs) GetAll(ctx sdk.Context) ([]*types.OnDemandLPRecord, error) {
	it, err := s.byID.Iterate(ctx, nil)
	if err != nil {
		return nil, err
	}
	var ret []*types.OnDemandLPRecord
	for ; it.Valid(); it.Next() {
		v, err := it.Value()
		if err != nil {
			return nil, err
		}
		ret = append(ret, &v)
	}
	return ret, nil
}

// reason is human-readable string for debugging/ux
func (s LPs) Del(ctx sdk.Context, id uint64, reason string) error {
	lp, err := s.byID.Get(ctx, id)
	if err != nil {
		return errorsmod.Wrap(err, "get id")
	}
	err = s.byID.Remove(ctx, id)
	if err != nil {
		return errorsmod.Wrap(err, "remove id")
	}
	err = s.byRollAppDenom.Remove(ctx, collections.Join3(lp.Lp.Rollapp, lp.Lp.Denom, id))
	if err != nil {
		return errorsmod.Wrap(err, "remove by rollapp denom")
	}
	err = s.byAddr.Remove(ctx, collections.Join(lp.Lp.FundsAddr, lp.Id))
	if err != nil {
		return errorsmod.Wrap(err, "remove by addr")
	}
	if err := uevent.EmitTypedEvent(ctx, &types.EventDeletedOnDemandLP{
		Id:        id,
		FundsAddr: lp.Lp.FundsAddr,
		Reason:    reason,
	}); err != nil {
		return errorsmod.Wrap(err, "event")
	}
	return nil
}

func (s LPs) GetByAddr(ctx sdk.Context, addr sdk.AccAddress) ([]*types.OnDemandLPRecord, error) {
	var ret []*types.OnDemandLPRecord
	rng := collections.NewPrefixedPairRange[string, uint64](addr.String())
	iter, err := s.byAddr.Iterate(ctx, rng)
	if err != nil {
		return nil, err
	}
	for ; iter.Valid(); iter.Next() {
		key, err := iter.Key()
		if err != nil {
			return nil, err
		}
		id := key.K2()
		lp, err := s.byID.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		ret = append(ret, &lp)
	}
	return ret, err
}

func (s LPs) GetOrderCompatibleLPs(ctx sdk.Context, o types.DemandOrder) ([]types.OnDemandLPRecord, error) {
	rol := o.RollappId
	denom := o.Denom()
	ranger := collections.NewSuperPrefixedTripleRange[string, string, uint64](rol, denom)
	iter, err := s.byRollAppDenom.Iterate(ctx, ranger)
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var compat []types.OnDemandLPRecord
	for ; iter.Valid(); iter.Next() {
		key, err := iter.Key()
		if err != nil {
			return nil, err
		}
		id := key.K3()

		lpr, err := s.byID.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		h := uint64(ctx.BlockHeight()) //nolint:gosec
		if lpr.Accepts(h, &o) && s.agentLive(ctx, lpr.Lp.AgentId) {
			compat = append(compat, lpr)
		}
	}
	return compat, nil
}

// agentLive reports whether an LP bound to agentID may fulfill: the agent must
// be fresh (live and within the liveness window). Unbound LPs (empty id) are
// always live.
func (s LPs) agentLive(ctx sdk.Context, agentID string) bool {
	if agentID == "" {
		return true
	}
	return s.agents.IsAgentFresh(ctx, agentID)
}

// NextID returns the current value of the LP id sequence.
func (s LPs) NextID(ctx sdk.Context) (uint64, error) {
	return s.nextID.Peek(ctx)
}

// SetNextID sets the LP id sequence, used on genesis import.
func (s LPs) SetNextID(ctx sdk.Context, id uint64) error {
	return s.nextID.Set(ctx, id)
}

// deterministicFulfillSeed derives the LP-shuffle seed from data the tx
// submitter cannot choose: the order id (per-order variation) mixed with the
// current block hash (per-block entropy neither the fulfiller nor the order
// creator controls at their respective action times). Consensus-safe: the
// header hash is consensus data identical across validators, and sha256 with
// fixed byte order is deterministic.
func deterministicFulfillSeed(ctx sdk.Context, orderID string) uint64 {
	h := sha256.New()
	_, _ = h.Write([]byte(orderID))
	_, _ = h.Write(ctx.HeaderHash())
	sum := h.Sum(nil)
	return binary.BigEndian.Uint64(sum[:8])
}

func (k Keeper) FulfillByOnDemandLP(ctx sdk.Context, order string, rng uint64) error {
	o, err := k.GetOutstandingOrder(ctx, order)
	if err != nil {
		return errorsmod.Wrap(err, "get outstanding order")
	}
	lps, err := k.LPs.GetOrderCompatibleLPs(ctx, *o)
	if err != nil {
		return errorsmod.Wrap(err, "get compatible lp")
	}
	// Lock the price/fee to the current height before moving funds and bookkeeping.
	o.ApplyEffectiveFee(uint64(ctx.BlockHeight())) //nolint:gosec
	for _, lp := range k.orderLPs(ctx, lps, rng) {
		err := k.fulfillBasic(ctx, o, lp.Lp.MustAddr())
		if err != nil {
			if errorsmod.IsOf(err, sdkerrors.ErrInsufficientFunds) {
				if err := k.LPs.Del(ctx, lp.Id, "out of funds"); err != nil {
					return errorsmod.Wrapf(err, "delete lp: %d", lp.Id)
				}
				ctx.Logger().Error("Fulfill via on demand dlp - insufficient funds.", "lp", lp.Id)
				// note: in case fulfill will get more complicated, we'll need to wrap this with cache ctx
				continue
			}
			return errorsmod.Wrap(err, "fulfill lp")
		}
		if err = uevent.EmitTypedEvent(ctx, &types.EventMatchedOnDemandLP{
			OrderId:   o.Id,
			LpId:      lp.Id,
			Fulfiller: lp.Lp.MustAddr().String(),
		}); err != nil {
			return errorsmod.Wrap(err, "emit event")
		}
		lp.RecordSpend(uint64(ctx.BlockHeight()), o.PriceAmount()) //nolint:gosec
		if err = k.LPs.Set(ctx, lp); err != nil {
			return errorsmod.Wrap(err, "set lp")
		}
		return nil
	}
	return errorsmod.Wrap(gerrc.ErrNotFound, "no compatible lp")
}

// orderLPs returns the order in which compatible LPs are offered the order;
// the first that can pay wins.
func (k Keeper) orderLPs(ctx sdk.Context, lps []types.OnDemandLPRecord, rng uint64) []types.OnDemandLPRecord {
	params := k.GetParams(ctx)
	if params.ReputationWeightingEnabled {
		return k.LPs.reputationOrder(ctx, lps, rng, params)
	}
	r := rand.New(rand.NewPCG(rng, 0)) //nolint:gosec // This is used for deterministic shuffling in order processing
	r.Shuffle(len(lps), func(i, j int) {
		lps[i], lps[j] = lps[j], lps[i]
	})
	return lps
}

type weightedLP struct {
	lp     types.OnDemandLPRecord
	key    *big.Int
	weight *big.Int
}

// reputationOrder returns lps as a weighted random permutation: each LP draws a
// uniform key from the consensus seed and is ranked by key/weight ascending, so
// a heavier LP tends to come first while equal weights give a uniform
// permutation. Weight is the floor plus the owned agent's average reputation
// score, so every LP keeps a nonzero share and the top edge is bounded.
func (s LPs) reputationOrder(ctx sdk.Context, lps []types.OnDemandLPRecord, rng uint64, p types.Params) []types.OnDemandLPRecord {
	ws := make([]weightedLP, len(lps))
	for i, lp := range lps {
		weight := uint64(p.ReputationWeightFloor) + s.averageScore(ctx, lp.Lp, uint64(p.ReputationBaselineScore))
		ws[i] = weightedLP{
			lp:     lp,
			key:    new(big.Int).SetUint64(selectionKey(rng, lp.Id)),
			weight: new(big.Int).SetUint64(max(weight, 1)),
		}
	}
	slices.SortFunc(ws, func(a, b weightedLP) int {
		// a.key/a.weight vs b.key/b.weight, cross-multiplied to stay in integers
		if c := new(big.Int).Mul(a.key, b.weight).Cmp(new(big.Int).Mul(b.key, a.weight)); c != 0 {
			return c
		}
		return cmp.Compare(a.lp.Id, b.lp.Id)
	})
	ret := make([]types.OnDemandLPRecord, len(ws))
	for i, w := range ws {
		ret[i] = w.lp
	}
	return ret
}

// averageScore is the bound agent's average reputation score clamped to the
// x/agent score scale. Binding an LP to an agent only checks that the agent
// exists, so the score is credited only when the LP's funds address is the
// agent's owner; otherwise anyone could borrow a well-rated agent's
// reputation. Every other case (unbound, unowned, agent keeper not wired, no
// feedback yet) gets baseline.
func (s LPs) averageScore(ctx sdk.Context, lp *types.OnDemandLP, baseline uint64) uint64 {
	if lp.AgentId == "" || s.agents == nil {
		return baseline
	}
	agent, ok := s.agents.GetAgent(ctx, lp.AgentId)
	if !ok || agent.Owner != lp.FundsAddr {
		return baseline
	}
	rep, ok := s.agents.GetReputation(ctx, lp.AgentId)
	if !ok || rep.Count == 0 {
		return baseline
	}
	return min(rep.ScoreSum/rep.Count, types.MaxReputationScore)
}

func selectionKey(rng, lpID uint64) uint64 {
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[:8], rng)
	binary.LittleEndian.PutUint64(buf[8:], lpID)
	sum := sha256.Sum256(buf[:])
	return binary.LittleEndian.Uint64(sum[:8])
}

func (k Keeper) CreateLP(ctx sdk.Context, lp *types.OnDemandLP) (uint64, error) {
	return k.LPs.Create(ctx, lp)
}

func (k Keeper) DeleteLP(ctx sdk.Context, owner sdk.AccAddress, id uint64, reason string) error {
	lp, err := k.LPs.Get(ctx, id)
	if errors.Is(err, collections.ErrNotFound) {
		return nil
	}
	if err != nil {
		return errorsmod.Wrap(err, "get")
	}
	if !lp.Lp.MustAddr().Equals(owner) {
		return errorsmod.Wrapf(gerrc.ErrPermissionDenied, "not owner: require %s, got %s", lp.Lp.FundsAddr, owner)
	}
	return k.LPs.Del(ctx, id, reason)
}

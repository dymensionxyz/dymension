package ibctesting_test

import (
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ratelimittypes "github.com/cosmos/ibc-apps/modules/rate-limiting/v8/types"
	transfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v8/modules/core/02-client/types"

	"github.com/dymensionxyz/dymension/v3/app/apptesting"
)

// Once the gate is open an hour's worth of block time clears a spent quota, so a sender who hit the limit can send
// again in the next window.
func (s *eibcSuite) TestRateLimitedTransferRecoversAfterQuotaWindow() {
	s.runRateLimitedTransfers(true)
}

// v4.0.3 behaviour: nothing advances the rate limiting module's hour epoch, so a spent quota is spent for good and
// the channel stays shut however much block time passes.
func (s *eibcSuite) TestRateLimitedTransferNeverRecoversBeforeActivation() {
	s.runRateLimitedTransfers(false)
}

func (s *eibcSuite) runRateLimitedTransfers(active bool) {
	if active {
		s.activate()
	}

	sender := s.hubChain().SenderAccount.GetAddress()
	denom := sdk.DefaultBondDenom
	channel := s.path.EndpointA.ChannelID

	// the sender has to hold more than the whole quota, and funding mints, so it is done before the rate limit
	// records the channel value
	supply := s.hubApp().BankKeeper.GetSupply(s.hubCtx(), denom).Amount
	apptesting.FundAccount(s.hubApp(), s.hubCtx(), sender, sdk.NewCoins(sdk.NewCoin(denom, supply)))

	s.Require().NoError(s.hubApp().RateLimitingKeeper.AddRateLimit(s.hubCtx(), &ratelimittypes.MsgAddRateLimit{
		Denom:          denom,
		ChannelId:      channel,
		MaxPercentSend: math.OneInt(),
		MaxPercentRecv: math.OneInt(),
		DurationHours:  1,
	}))

	limit, found := s.hubApp().RateLimitingKeeper.GetRateLimit(s.hubCtx(), denom, channel)
	s.Require().True(found)

	// the quota is 1% of the channel value, so two sends of 0.6% each cannot both fit in one window
	amt := limit.Flow.ChannelValue.MulRaw(6).QuoRaw(1000)
	send := func() error {
		msg := transfertypes.NewMsgTransfer(
			s.path.EndpointA.ChannelConfig.PortID, channel, sdk.NewCoin(denom, amt),
			sender.String(), s.rollappSender(), clienttypes.NewHeight(100, 110), 0, "",
		)
		_, err := s.hubChain().SendMsgs(msg)
		return err
	}

	s.Require().NoError(send())
	s.Require().ErrorContains(send(), ratelimittypes.ErrQuotaExceeded.Error())

	s.coordinator.IncrementTimeBy(2 * time.Hour)
	s.coordinator.CommitBlock(s.hubChain())
	s.coordinator.CommitBlock(s.hubChain())

	if !active {
		s.Require().ErrorContains(send(), ratelimittypes.ErrQuotaExceeded.Error())
		return
	}

	s.Require().NoError(send())
}

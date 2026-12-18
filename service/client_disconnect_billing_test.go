package service

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	disconnectUserId     = 701
	disconnectTokenId    = 702
	disconnectTokenKey   = "client-disconnect"
	disconnectStartQuota = 10_000
	disconnectPreConsume = 5_000
)

// newDisconnectBillingCase pre-consumes like a real relay request and returns
// a cancel func that simulates the client closing the connection.
func newDisconnectBillingCase(t *testing.T, priceData types.PriceData) (*gin.Context, *relaycommon.RelayInfo, context.CancelFunc) {
	t.Helper()
	truncate(t)
	// Below the trust quota, so the request really pre-consumes.
	seedUser(t, disconnectUserId, disconnectStartQuota)
	seedToken(t, disconnectTokenId, disconnectUserId, disconnectTokenKey, disconnectStartQuota)

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	reqCtx, cancel := context.WithCancel(req.Context())
	t.Cleanup(cancel)
	ctx.Request = req.WithContext(reqCtx)

	info := &relaycommon.RelayInfo{
		UserId:          disconnectUserId,
		TokenId:         disconnectTokenId,
		TokenKey:        disconnectTokenKey,
		RequestId:       t.Name(),
		OriginModelName: "gpt-disconnect-test",
		StartTime:       time.Now(),
		UserSetting:     dto.UserSetting{BillingPreference: "wallet_only"},
		PriceData:       priceData,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: 703,
			// These cases exercise the failure settlements, which only apply to
			// channels that do not follow official new-api.
			ChannelOtherSettings: dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeContinue},
		},
	}
	info.SetEstimatePromptTokens(1_000)

	require.Nil(t, PreConsumeBilling(ctx, disconnectPreConsume, info))
	require.Equal(t, disconnectStartQuota-disconnectPreConsume, getUserQuota(t, disconnectUserId))
	return ctx, info, cancel
}

func tokenPriced() types.PriceData {
	return types.PriceData{
		ModelRatio:      1,
		CompletionRatio: 1,
		GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
	}
}

func TestClientDisconnectAfterUpstreamSendChargesPromptTokens(t *testing.T) {
	ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
	info.MarkUpstreamStart()
	cancel()

	settled := SettleClientDisconnectBilling(ctx, info)

	require.True(t, settled)
	session := info.Billing.(*BillingSession)
	assert.False(t, session.NeedsRefund(), "settled session must not be refunded")
	charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
	assert.Positive(t, charged, "prompt tokens must be charged")
	assert.Less(t, charged, disconnectPreConsume, "only the input side is charged, not the full reservation")
}

func TestClientDisconnectBeforeUpstreamSendKeepsRefund(t *testing.T) {
	ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
	cancel()

	assert.False(t, SettleClientDisconnectBilling(ctx, info))
	assert.True(t, info.Billing.(*BillingSession).NeedsRefund())
}

func TestUpstreamFailureWithoutClientDisconnectKeepsRefund(t *testing.T) {
	ctx, info, _ := newDisconnectBillingCase(t, tokenPriced())
	info.MarkUpstreamStart()

	assert.False(t, SettleClientDisconnectBilling(ctx, info))
	assert.True(t, info.Billing.(*BillingSession).NeedsRefund())
}

func newProxiedRequestContext(t *testing.T, cfRay string) (*gin.Context, *httptest.ResponseRecorder, context.CancelFunc) {
	t.Helper()
	prevEnabled, prevMax := common.CloudflareDisconnectBillingEnabled, common.CloudflareDisconnectBillingMaxSeconds
	common.CloudflareDisconnectBillingEnabled, common.CloudflareDisconnectBillingMaxSeconds = true, 1800
	t.Cleanup(func() {
		common.CloudflareDisconnectBillingEnabled, common.CloudflareDisconnectBillingMaxSeconds = prevEnabled, prevMax
	})
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest("POST", "/v1beta/models/gemini:generateContent", nil)
	if cfRay != "" {
		req.Header.Set("Cf-Ray", cfRay)
	}
	reqCtx, cancel := context.WithCancel(req.Context())
	t.Cleanup(cancel)
	ctx.Request = req.WithContext(reqCtx)
	return ctx, recorder, cancel
}

func TestDisconnectAfterUpstreamContactKeepsRelayRunning(t *testing.T) {
	for name, cfRay := range map[string]string{"through Cloudflare": "8f0c1d2e3a4b5c6d-SJC", "direct or through a downstream gateway": ""} {
		t.Run(name, func(t *testing.T) {
			ctx, recorder, cancel := newProxiedRequestContext(t, cfRay)
			release := DetachProxiedClientCancellation(ctx)
			defer release()

			_, err := ctx.Writer.WriteString("before")
			require.NoError(t, err)
			BeginUpstreamRequest(ctx, nil)
			assert.False(t, ClientRequestCanceled(ctx))

			// The client leaves while the response is still flowing: a user
			// stopping the reply is detached just like an idle cut.
			cancel()

			require.Eventually(t, func() bool { return ProxiedClientGone(ctx) }, time.Second, time.Millisecond)
			assert.NoError(t, ctx.Request.Context().Err(), "upstream context must survive the disconnect")
			assert.True(t, ClientRequestCanceled(ctx), "retry and refund paths must still see the client as gone")
			n, err := ctx.Writer.WriteString("after")
			require.NoError(t, err)
			assert.Equal(t, len("after"), n)
			assert.Equal(t, "before", recorder.Body.String(), "writes after the disconnect are discarded")

			streamSteps := 0
			clientGone := ctx.Stream(func(w io.Writer) bool {
				streamSteps++
				return streamSteps < 3
			})
			assert.False(t, clientGone, "c.Stream handlers must keep reading upstream after the disconnect")
			assert.Equal(t, 3, streamSteps)
			closeNotify := ctx.Writer.CloseNotify()

			release()
			assert.Error(t, ctx.Request.Context().Err(), "release must cancel the detached relay")
			select {
			case <-closeNotify:
			case <-time.After(time.Second):
				t.Fatal("CloseNotify must fire once the relay ends")
			}
		})
	}
}

// ResolveClientDisconnectPolicy: an explicit channel mode decides, the legacy
// boolean is still honored, and only an unset channel follows the global
// default.
func TestResolveClientDisconnectPolicy(t *testing.T) {
	prevEnabled := common.CloudflareDisconnectBillingEnabled
	prevMax := common.CloudflareDisconnectBillingMaxSeconds
	common.CloudflareDisconnectBillingMaxSeconds = 1800
	t.Cleanup(func() {
		common.CloudflareDisconnectBillingEnabled = prevEnabled
		common.CloudflareDisconnectBillingMaxSeconds = prevMax
	})
	setAbnormalOption(t, "continue_after_cloudflare_truncation", true, true)
	stop := false
	keep := true
	globalMax := 30 * time.Minute
	tests := []struct {
		name       string
		globalOn   bool
		mode       string
		legacy     *bool
		maxSeconds int
		wantMode   string
		wantSource string
		wantMax    time.Duration
	}{
		{name: "an unset channel follows an enabled global default", globalOn: true, wantMode: dto.ClientDisconnectModeContinue, wantSource: "global", wantMax: globalMax},
		{name: "an unset channel follows a disabled global default", wantMode: dto.ClientDisconnectModeNewAPI, wantSource: "global", wantMax: globalMax},
		{name: "an explicit channel mode overrides an enabled global default", globalOn: true, mode: dto.ClientDisconnectModeNewAPI, wantMode: dto.ClientDisconnectModeNewAPI, wantSource: "channel", wantMax: globalMax},
		{name: "an explicit continue overrides a disabled global default", mode: dto.ClientDisconnectModeContinue, wantMode: dto.ClientDisconnectModeContinue, wantSource: "channel", wantMax: globalMax},
		{name: "a channel read time overrides the global one", globalOn: true, mode: dto.ClientDisconnectModeSub2API, maxSeconds: 60, wantMode: dto.ClientDisconnectModeSub2API, wantSource: "channel", wantMax: time.Minute},
		{name: "the legacy true maps to continue", globalOn: true, legacy: &keep, wantMode: dto.ClientDisconnectModeContinue, wantSource: "channel", wantMax: globalMax},
		{name: "the legacy false maps to newapi", globalOn: true, legacy: &stop, wantMode: dto.ClientDisconnectModeNewAPI, wantSource: "channel", wantMax: globalMax},
		{name: "the mode wins over the legacy value", mode: dto.ClientDisconnectModeSub2API, legacy: &keep, wantMode: dto.ClientDisconnectModeSub2API, wantSource: "channel", wantMax: globalMax},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			common.CloudflareDisconnectBillingEnabled = tt.globalOn
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{
				ClientDisconnectMode:          tt.mode,
				ContinueAfterClientDisconnect: tt.legacy,
				ClientDisconnectMaxSeconds:    tt.maxSeconds,
			}}}
			assert.Equal(t, ClientDisconnectPolicy{Mode: tt.wantMode, Source: tt.wantSource, MaxRun: tt.wantMax}, ResolveClientDisconnectPolicy(info))
		})
	}
}

func TestBeginUpstreamRequestAppliesModePerRequestShape(t *testing.T) {
	tests := []struct {
		name         string
		mode         string
		stream       bool
		wantDetached bool
	}{
		{name: "continue keeps a stream reading", mode: dto.ClientDisconnectModeContinue, stream: true, wantDetached: true},
		{name: "continue keeps a non-stream request running", mode: dto.ClientDisconnectModeContinue, wantDetached: true},
		{name: "newapi stops a stream", mode: dto.ClientDisconnectModeNewAPI, stream: true},
		{name: "newapi stops a non-stream request", mode: dto.ClientDisconnectModeNewAPI},
		{name: "sub2api keeps a stream reading", mode: dto.ClientDisconnectModeSub2API, stream: true, wantDetached: true},
		{name: "sub2api keeps a non-stream request running", mode: dto.ClientDisconnectModeSub2API, wantDetached: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, _, cancel := newProxiedRequestContext(t, "")
			release := DetachProxiedClientCancellation(ctx)
			defer release()
			info := &relaycommon.RelayInfo{
				IsStream:    tt.stream,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{ClientDisconnectMode: tt.mode}},
			}
			BeginUpstreamRequest(ctx, info)
			cancel()

			if tt.wantDetached {
				require.Eventually(t, func() bool { return ProxiedClientGone(ctx) }, time.Second, time.Millisecond)
				assert.NoError(t, ctx.Request.Context().Err(), "the relay keeps running after the disconnect")
			} else {
				select {
				case <-ctx.Request.Context().Done():
				case <-time.After(time.Second):
					t.Fatal("relay context was not cancelled")
				}
				assert.True(t, ClientRequestCanceled(ctx))
				assert.False(t, ProxiedClientGone(ctx))
			}
			policy, ok := AppliedClientDisconnectPolicy(ctx)
			require.True(t, ok)
			assert.Equal(t, tt.mode, policy.Mode)
		})
	}
}

// The policy is resolved per attempt: a request that detached for a continuing
// channel is reattached for an official-mode retry, so the client leaving stops
// that attempt and the consume log records the mode of the attempt actually
// used.
func TestRetryOntoStoppingChannelRestoresClientCancellation(t *testing.T) {
	ctx, _, cancel := newProxiedRequestContext(t, "")
	release := DetachProxiedClientCancellation(ctx)
	defer release()

	BeginUpstreamRequest(ctx, &relaycommon.RelayInfo{
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeContinue}},
	})
	policy, ok := AppliedClientDisconnectPolicy(ctx)
	require.True(t, ok)
	require.Equal(t, "continue", policy.Effective)

	BeginUpstreamRequest(ctx, &relaycommon.RelayInfo{
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeNewAPI}},
	})

	policy, ok = AppliedClientDisconnectPolicy(ctx)
	require.True(t, ok)
	assert.Equal(t, "stop", policy.Effective)
	assert.Equal(t, dto.ClientDisconnectModeNewAPI, policy.Mode)
	assert.Zero(t, policy.MaxRunSeconds)

	cancel()
	require.Eventually(t, func() bool { return ClientRequestCanceled(ctx) }, time.Second, time.Millisecond)
	assert.False(t, ProxiedClientGone(ctx), "the retry follows the client connection again")
}

func TestDisconnectBeforeUpstreamContactCancelsRelay(t *testing.T) {
	tests := []struct {
		name            string
		cfRay           string
		contacted       bool
		globalOff       bool
		mode            string
		contactAfterCut bool
	}{
		{name: "direct client leaves before the upstream call", cfRay: ""},
		{name: "Cloudflare client leaves before the upstream call", cfRay: "8f0c1d2e3a4b5c6d-SJC"},
		{name: "upstream contacted with the global default switched off", contacted: true, globalOff: true},
		{name: "upstream contacted on a channel aligned with new-api", contacted: true, mode: dto.ClientDisconnectModeNewAPI},
		{name: "upstream call starts after the client already left", contactAfterCut: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.globalOff {
				setAbnormalOption(t, "continue_after_cloudflare_truncation", false, true)
			}
			ctx, _, cancel := newProxiedRequestContext(t, tt.cfRay)
			release := DetachProxiedClientCancellation(ctx)
			defer release()
			info := &relaycommon.RelayInfo{
				IsStream: true,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelOtherSettings: dto.ChannelOtherSettings{
					ClientDisconnectMode: tt.mode,
				}},
			}
			if tt.contacted {
				BeginUpstreamRequest(ctx, info)
			}

			cancel()
			if tt.contactAfterCut {
				BeginUpstreamRequest(ctx, info)
			}

			select {
			case <-ctx.Request.Context().Done():
			case <-time.After(time.Second):
				t.Fatal("relay context was not cancelled")
			}
			assert.True(t, ClientRequestCanceled(ctx))
			assert.False(t, ProxiedClientGone(ctx))
			if tt.contacted {
				policy, ok := AppliedClientDisconnectPolicy(ctx)
				require.True(t, ok)
				assert.Equal(t, "stop", policy.Effective)
			}
		})
	}
}

// A request whose upstream broke off a stream after reporting usage is
// charged that usage, as the upstream bills it, and its user sees an ordinary
// consume log with no error log; admins keep the failure. This holds when the
// client left too. Anything else the upstream did not bill, or that is free by
// setting, is still refunded.
func TestUpstreamBilledFailureSettlement(t *testing.T) {
	oldErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = oldErrorLog })
	reported := &dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000}
	for _, tc := range []struct {
		name        string
		mode        string
		usage       *dto.Usage
		perCall     bool
		policyBlock bool
		clientLeft  bool
		wantCharged int
	}{
		{name: "reported usage is charged", usage: reported, wantCharged: 1_000},
		{name: "nothing reported is refunded"},
		{name: "a per-call model is refunded", usage: reported, perCall: true},
		{name: "a free safety block is refunded", usage: reported, policyBlock: true},
		{name: "a client that left still pays what upstream reported", usage: reported, clientLeft: true, wantCharged: 1_000},
		// Official new-api refunds a request its upstream broke off, so an
		// aligned channel must not settle the reported usage.
		{name: "a channel aligned with official new-api is refunded", mode: dto.ClientDisconnectModeNewAPI, usage: reported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			priceData := tokenPriced()
			if tc.perCall {
				priceData.UsePrice = true
				priceData.ModelPrice = 0.01
			}
			ctx, info, cancel := newDisconnectBillingCase(t, priceData)
			info.IsStream = true
			if tc.mode != "" {
				info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: tc.mode}
			}
			info.MarkUpstreamStart()
			info.UpstreamAttempt().MarkRequestSent()
			info.UpstreamAttempt().MarkResponse()
			info.UpstreamAttempt().ReportUsage(tc.usage)
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.RequireTerminal()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, errors.New("upstream error event"))
			if tc.policyBlock {
				setPolicyBlock(info)
			}
			if tc.clientLeft {
				cancel()
			}

			charges := ChargesUpstreamBilledFailure(ctx, info)
			if charges {
				MarkUpstreamBilledFailure(ctx)
			}
			RecordRelayErrorLog(ctx, 703, relaytypes.NewError(errors.New("Upstream request failed"), relaytypes.ErrorCodeBadResponse), info)
			settled := SettleUpstreamBilledFailure(ctx, info)
			info.Billing.Refund(ctx)

			assert.Equal(t, tc.wantCharged > 0, charges)
			assert.Equal(t, tc.wantCharged > 0, settled)
			require.Eventually(t, func() bool {
				return disconnectStartQuota-getUserQuota(t, disconnectUserId) == tc.wantCharged
			}, 5*time.Second, 10*time.Millisecond, "the user pays %d", tc.wantCharged)
			var errorLogs int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeError).Count(&errorLogs).Error)
			if tc.wantCharged == 0 {
				assert.EqualValues(t, 1, errorLogs, "a refunded failure keeps its error log")
				return
			}
			assert.Zero(t, errorLogs)
			log := lastConsumeLog(t)
			assert.Equal(t, tc.wantCharged, log.Quota)
			assert.Equal(t, 1_000, log.PromptTokens)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			assert.NotContains(t, other, "stream_status")
			assert.NotContains(t, other, "termination")
			adminInfo, _ := other["admin_info"].(map[string]any)
			assert.Contains(t, adminInfo, "upstream_billed_failure")
		})
	}
}

func TestClientDisconnectOnPerCallModelKeepsRefund(t *testing.T) {
	priceData := tokenPriced()
	priceData.UsePrice = true
	priceData.ModelPrice = 0.01
	ctx, info, cancel := newDisconnectBillingCase(t, priceData)
	info.MarkUpstreamStart()
	cancel()

	assert.False(t, SettleClientDisconnectBilling(ctx, info))
	assert.True(t, info.Billing.(*BillingSession).NeedsRefund())
}

func lastConsumeLog(t *testing.T) model.Log {
	t.Helper()
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Order("id desc").First(&log).Error)
	return log
}

const waivedMarker = `"abnormal_charge_waived":true`

// setPolicyBlock marks the request as refused by an upstream safety policy.
func setPolicyBlock(info *relaycommon.RelayInfo) {
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.MarkPolicyBlocked("cyber_policy")
}

const policyBlockWaiver = "Not charged: upstream blocked the request by a safety policy"

func TestAbnormalBillingDecidesDisconnectSettlement(t *testing.T) {
	tests := []struct {
		name         string
		arrange      func(info *relaycommon.RelayInfo)
		wantSettled  bool
		wantCharged  bool
		wantContains string
		wantAbsent   string
	}{
		{
			name: "client leaves before upstream answers and is charged the estimated input",
			arrange: func(info *relaycommon.RelayInfo) {
				info.UpstreamAttempt().MarkRequestSent()
				info.UpstreamAttempt().Fail(context.Canceled, true)
			},
			wantSettled: true, wantCharged: true,
			wantContains: "Client disconnected after the request reached the upstream, billed by the estimated input",
			wantAbsent:   "billed by the usage produced",
		},
		{
			name: "client leaves before the request was fully sent and is charged",
			arrange: func(info *relaycommon.RelayInfo) {
				info.UpstreamAttempt().Fail(context.Canceled, true)
			},
			wantSettled: true, wantCharged: true,
		},
		{
			name: "client leaves while reading a non-stream body and is charged",
			arrange: func(info *relaycommon.RelayInfo) {
				info.UpstreamAttempt().MarkRequestSent()
				info.UpstreamAttempt().MarkResponse()
				info.UpstreamAttempt().Fail(context.Canceled, true)
			},
			wantSettled: true, wantCharged: true,
		},
		{
			name: "a client leaving a request upstream blocked by a safety policy is not charged",
			arrange: func(info *relaycommon.RelayInfo) {
				info.UpstreamAttempt().MarkRequestSent()
				info.UpstreamAttempt().MarkResponse()
				info.UpstreamAttempt().Fail(context.Canceled, true)
				setPolicyBlock(info)
			},
			wantSettled: true, wantCharged: false,
			wantContains: policyBlockWaiver,
		},
		{
			name: "upstream failure before answering stays refunded",
			arrange: func(info *relaycommon.RelayInfo) {
				info.UpstreamAttempt().MarkRequestSent()
				info.UpstreamAttempt().Fail(io.ErrUnexpectedEOF, false)
			},
			wantSettled: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
			info.MarkUpstreamStart()
			tt.arrange(info)
			cancel()

			settled := SettleClientDisconnectBilling(ctx, info)

			require.Equal(t, tt.wantSettled, settled)
			session := info.Billing.(*BillingSession)
			if !tt.wantSettled {
				assert.True(t, session.NeedsRefund(), "an unsettled session must fall back to the refund")
				return
			}
			assert.False(t, session.NeedsRefund())
			charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
			log := lastConsumeLog(t)
			if tt.wantCharged {
				assert.Positive(t, charged)
				assert.Equal(t, charged, log.Quota)
				assert.NotContains(t, log.Other, waivedMarker)
			} else {
				assert.Zero(t, charged, "a waived charge must return the whole reservation")
				assert.Zero(t, getTokenUsedQuota(t, disconnectTokenId))
				assert.Zero(t, log.Quota)
				assert.Contains(t, log.Other, waivedMarker)
			}
			if tt.wantContains != "" {
				assert.Contains(t, log.Content, tt.wantContains)
			}
			if tt.wantAbsent != "" {
				assert.NotContains(t, log.Content, tt.wantAbsent)
			}
		})
	}
}

func TestAbnormalBillingDecidesStreamSettlement(t *testing.T) {
	streamEndedBy := func(reason relaycommon.StreamEndReason, endErr error, completed bool) func(info *relaycommon.RelayInfo) {
		return func(info *relaycommon.RelayInfo) {
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.RequireTerminal()
			if completed {
				info.StreamStatus.MarkCompleted()
			}
			info.StreamStatus.SetEndReason(reason, endErr)
		}
	}
	clientGone := streamEndedBy(relaycommon.StreamEndReasonClientGone, context.Canceled, false)
	upstreamReset := streamEndedBy(relaycommon.StreamEndReasonScannerErr, io.ErrUnexpectedEOF, false)
	// Codex sends cyber_policy as response.failed; Sub2API's chat streams send
	// it as a bare error chunk that leaves the stream looking complete.
	responseFailedByPolicy := func(info *relaycommon.RelayInfo) {
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.RequireTerminal()
		info.StreamStatus.MarkFailed("cyber_policy", "", 0)
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	}
	bareChunkPolicyBlock := func(info *relaycommon.RelayInfo) {
		streamEndedBy(relaycommon.StreamEndReasonDone, nil, false)(info)
		setPolicyBlock(info)
	}
	tests := []struct {
		name         string
		chargePolicy bool
		arrange      func(info *relaycommon.RelayInfo)
		wantCharged  bool
	}{
		{name: "client leaves mid-stream and is charged the usage so far", arrange: clientGone, wantCharged: true},
		{name: "client leaving after the completion event is charged", arrange: streamEndedBy(relaycommon.StreamEndReasonClientGone, context.Canceled, true), wantCharged: true},
		{name: "upstream resets mid-stream and is charged the usage so far", arrange: upstreamReset, wantCharged: true},
		{name: "stream ending without its completion event is charged", arrange: streamEndedBy(relaycommon.StreamEndReasonEOF, nil, false), wantCharged: true},
		{name: "a completed stream is charged", arrange: streamEndedBy(relaycommon.StreamEndReasonDone, nil, true), wantCharged: true},
		{name: "response failed by a safety policy is free by default", arrange: responseFailedByPolicy, wantCharged: false},
		{name: "a bare safety policy error chunk is free by default", arrange: bareChunkPolicyBlock, wantCharged: false},
		{name: "a safety policy block is charged once its switch is on", chargePolicy: true, arrange: responseFailedByPolicy, wantCharged: true},
		{name: "a bare safety policy chunk is charged once its switch is on", chargePolicy: true, arrange: bareChunkPolicyBlock, wantCharged: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setAbnormalOption(t, "charge_policy_block", tt.chargePolicy, false)
			ctx, info, _ := newDisconnectBillingCase(t, tokenPriced())
			info.IsStream = true
			info.MarkUpstreamStart()
			info.UpstreamAttempt().MarkRequestSent()
			info.UpstreamAttempt().MarkResponse()
			tt.arrange(info)

			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

			charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
			log := lastConsumeLog(t)
			assert.Equal(t, charged, log.Quota)
			if tt.wantCharged {
				assert.Equal(t, 1_200, charged)
				assert.NotContains(t, log.Other, waivedMarker)
				return
			}
			assert.Zero(t, charged)
			assert.Zero(t, getTokenUsedQuota(t, disconnectTokenId))
			assert.Contains(t, log.Other, waivedMarker)
			assert.Contains(t, log.Content, policyBlockWaiver)
		})
	}
}

// setAbnormalOption sets one abnormal billing option for a test and restores
// its default afterwards.
func setAbnormalOption(t *testing.T, field string, value, defaultValue bool) {
	t.Helper()
	settings := config.GlobalConfig.Get("abnormal_billing_setting")
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{field: strconv.FormatBool(value)}))
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{field: strconv.FormatBool(defaultValue)}))
	})
}

func TestDetachedRelayIsChargedActualUsage(t *testing.T) {
	tests := []struct {
		name           string
		respondedFirst bool
		policyBlocked  bool
		viaCloudflare  bool
		wantCharged    bool
		wantMessage    string
	}{
		{name: "truncated before upstream answered", viaCloudflare: true, wantCharged: true, wantMessage: "through Cloudflare"},
		{name: "truncated while upstream was answering", respondedFirst: true, viaCloudflare: true, wantCharged: true, wantMessage: "through Cloudflare"},
		{name: "client left while upstream was answering", respondedFirst: true, wantCharged: true, wantMessage: "reached the upstream"},
		{name: "truncated on a request upstream blocked by a safety policy", respondedFirst: true, policyBlocked: true, wantCharged: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, info, _ := newDisconnectBillingCase(t, tokenPriced())
			if tt.policyBlocked {
				setPolicyBlock(info)
			}
			info.MarkUpstreamStart()
			info.UpstreamAttempt().MarkRequestSent()
			info.UpstreamAttempt().MarkResponse()
			// The relay keeps running after a truncation and ends normally; only
			// the moment the client left relative to the first response counts.
			truncatedAt := time.Now().Add(-time.Hour)
			if tt.respondedFirst {
				truncatedAt = time.Now().Add(time.Hour)
			}
			writer := &detachedClientWriter{ResponseWriter: ctx.Writer, clientCtx: context.Background(), relayCtx: context.Background(), viaCloudflare: tt.viaCloudflare}
			writer.truncatedAtUnixNs.Store(truncatedAt.UnixNano())
			writer.truncated.Store(true)
			ctx.Set(detachedClientWriterKey, writer)

			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

			charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
			log := lastConsumeLog(t)
			if tt.wantCharged {
				assert.Equal(t, 1_200, charged)
				assert.Contains(t, log.Content, "billed by actual usage")
				assert.Contains(t, log.Content, tt.wantMessage)
				return
			}
			assert.Zero(t, charged)
			assert.NotContains(t, log.Content, "billed by actual usage", "a waived log must not claim a charge")
		})
	}
}

// A channel aligned with new-api stops a stream and bills only the usage
// produced so far, tells its user why, and leaves the deciding mode for
// administrators in the consume log.
func TestClientDisconnectStoppedChannelBillsProducedUsage(t *testing.T) {
	ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
	info.IsStream = true
	info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeNewAPI}
	release := DetachProxiedClientCancellation(ctx)
	defer release()
	info.MarkUpstreamStart()
	BeginUpstreamRequest(ctx, info)
	cancel()

	PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

	charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
	log := lastConsumeLog(t)
	assert.Equal(t, 1_200, charged)
	assert.Contains(t, log.Content, "Client disconnected and the request was stopped after reaching the upstream, billed by the usage produced")
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	adminInfo, _ := other["admin_info"].(map[string]any)
	policy, _ := adminInfo["client_disconnect_policy"].(map[string]any)
	assert.Equal(t, "stop", policy["effective"])
	assert.Equal(t, dto.ClientDisconnectModeNewAPI, policy["mode"])
	assert.Equal(t, "channel", policy["source"])
}

// A Sub2API-aligned channel keeps every non-stream request running after its
// client left and settles the usage its upstream reported instead of refunding
// the reservation; the request format makes no difference.
func TestSub2APIModeBillsNonStreamAfterClientDisconnect(t *testing.T) {
	for _, format := range []relaytypes.RelayFormat{relaytypes.RelayFormatOpenAI, relaytypes.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) {
			ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
			info.IsStream = false
			info.RelayFormat = format
			info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeSub2API}
			release := DetachProxiedClientCancellation(ctx)
			defer release()
			info.MarkUpstreamStart()
			BeginUpstreamRequest(ctx, info)
			cancel()

			require.Eventually(t, func() bool { return ProxiedClientGone(ctx) }, time.Second, time.Millisecond)
			assert.NoError(t, ctx.Request.Context().Err(), "the relay keeps running after the disconnect")
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

			charged := disconnectStartQuota - getUserQuota(t, disconnectUserId)
			assert.Equal(t, 1_200, charged)
			log := lastConsumeLog(t)
			assert.Equal(t, 1_200, log.Quota)
			assert.Contains(t, log.Content, "billed by actual usage")
		})
	}
}

// A channel aligned with official new-api stops a non-stream request as soon
// as its client disconnects and refunds the whole reservation, exactly as
// official new-api does; it never charges the estimated input.
func TestOfficialNewAPIModeRefundsStoppedNonStreamRequest(t *testing.T) {
	ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
	info.IsStream = false
	info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeNewAPI}
	release := DetachProxiedClientCancellation(ctx)
	defer release()
	info.MarkUpstreamStart()
	BeginUpstreamRequest(ctx, info)
	cancel()

	require.Eventually(t, func() bool { return ctx.Request.Context().Err() != nil }, time.Second, time.Millisecond,
		"the relay must not keep running after the client left")
	assert.True(t, ClientRequestCanceled(ctx))
	assert.False(t, ClientDisconnectStopped(ctx) && ctx.GetBool(clientDisconnectEstimatedKey))
	assert.False(t, SettleUpstreamBilledFailure(ctx, info))
	assert.False(t, SettleClientDisconnectBilling(ctx, info))
	require.True(t, info.Billing.(*BillingSession).NeedsRefund())
	info.Billing.Refund(ctx)

	require.Eventually(t, func() bool {
		return getUserQuota(t, disconnectUserId) == disconnectStartQuota
	}, 5*time.Second, 10*time.Millisecond, "the whole reservation must return")
}

// A Sub2API-aligned channel bills nothing for a response its upstream broke
// off before producing any output, the shape in which no usage reaches the
// gateway; the other modes keep charging the input there, and a response that
// produced output is charged on every mode.
func TestSub2APIUpstreamBreakWithoutOutputIsFree(t *testing.T) {
	// clientLeaves has the client disconnect after the upstream started
	// answering; the channel keeps reading, so the upstream still ends the
	// response.
	upstreamBreak := func(t *testing.T, mode string, clientLeaves bool) (*gin.Context, *relaycommon.RelayInfo) {
		t.Helper()
		ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
		info.IsStream = true
		info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: mode}
		release := DetachProxiedClientCancellation(ctx)
		t.Cleanup(release)
		info.MarkUpstreamStart()
		BeginUpstreamRequest(ctx, info)
		info.UpstreamAttempt().MarkRequestSent()
		info.UpstreamAttempt().MarkResponse()
		if clientLeaves {
			cancel()
			require.Eventually(t, func() bool { return ProxiedClientGone(ctx) }, time.Second, time.Millisecond)
		}
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.RequireTerminal()
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, errors.New("upstream error event"))
		return ctx, info
	}

	t.Run("sub2api leaves a response without output uncharged", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, false)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000}, nil)

		assert.Zero(t, disconnectStartQuota-getUserQuota(t, disconnectUserId))
		assert.Contains(t, lastConsumeLog(t).Content, "Not charged: upstream interrupted the response before producing output")
	})

	t.Run("sub2api charges a response that produced output", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, false)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

		assert.Equal(t, 1_200, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})

	t.Run("continue keeps charging the input", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeContinue, false)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000}, nil)

		assert.Equal(t, 1_000, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})

	t.Run("the failure settlement follows the same rule", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, false)
		info.UpstreamAttempt().ReportUsage(&dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000})

		require.True(t, SettleUpstreamBilledFailure(ctx, info))
		assert.Zero(t, disconnectStartQuota-getUserQuota(t, disconnectUserId))
		assert.False(t, info.Billing.(*BillingSession).NeedsRefund(), "the zero charge settles the reservation")
	})

	t.Run("sub2api stays free when the client also left", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, true)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000}, nil)

		assert.Zero(t, disconnectStartQuota-getUserQuota(t, disconnectUserId))
		assert.Contains(t, lastConsumeLog(t).Content, "Not charged: upstream interrupted the response before producing output")
	})

	t.Run("sub2api leaves an interrupted response with locally estimated usage uncharged", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, true)
		info.StreamStatus.MarkFailed("upstream_error", "server_error", 0)
		common.SetContextKey(ctx, constant.ContextKeyUsageEstimated, true)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 1, TotalTokens: 1_001}, nil)

		assert.Zero(t, disconnectStartQuota-getUserQuota(t, disconnectUserId))
		assert.Contains(t, lastConsumeLog(t).Content, "Not charged: upstream did not report usage for the interrupted response")
	})

	t.Run("sub2api still charges an interrupted response whose usage the upstream reported", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, true)
		info.StreamStatus.MarkFailed("upstream_error", "server_error", 0)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 1, TotalTokens: 1_001}, nil)

		assert.Equal(t, 1_001, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})

	t.Run("sub2api charges a completed response with locally estimated usage", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, false)
		info.StreamStatus.MarkCompleted()
		common.SetContextKey(ctx, constant.ContextKeyUsageEstimated, true)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 1, TotalTokens: 1_001}, nil)

		assert.Equal(t, 1_001, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})

	t.Run("continue still charges estimated usage on an interrupted response", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeContinue, true)
		info.StreamStatus.MarkFailed("upstream_error", "server_error", 0)
		common.SetContextKey(ctx, constant.ContextKeyUsageEstimated, true)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 1, TotalTokens: 1_001}, nil)

		assert.Equal(t, 1_001, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})

	t.Run("sub2api does not charge the prompt estimate when the client also left", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeSub2API, true)

		require.True(t, SettleClientDisconnectBilling(ctx, info))
		assert.Zero(t, disconnectStartQuota-getUserQuota(t, disconnectUserId))
		assert.False(t, info.Billing.(*BillingSession).NeedsRefund(), "the zero charge settles the reservation")
	})

	t.Run("continue still charges the input when the client also left", func(t *testing.T) {
		ctx, info := upstreamBreak(t, dto.ClientDisconnectModeContinue, true)
		PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, TotalTokens: 1_000}, nil)

		assert.Equal(t, 1_000, disconnectStartQuota-getUserQuota(t, disconnectUserId))
	})
}

// A channel that keeps reading records the continue mode in the consume log,
// including the read-time override it applied, and keeps the relay alive even
// while the global default is off.
func TestContinuingChannelRecordsPolicyInConsumeLog(t *testing.T) {
	prevEnabled := common.CloudflareDisconnectBillingEnabled
	common.CloudflareDisconnectBillingEnabled = false
	t.Cleanup(func() { common.CloudflareDisconnectBillingEnabled = prevEnabled })

	ctx, info, cancel := newDisconnectBillingCase(t, tokenPriced())
	info.IsStream = true
	info.ChannelOtherSettings = dto.ChannelOtherSettings{ClientDisconnectMode: dto.ClientDisconnectModeContinue, ClientDisconnectMaxSeconds: 60}
	release := DetachProxiedClientCancellation(ctx)
	defer release()
	info.MarkUpstreamStart()
	BeginUpstreamRequest(ctx, info)
	cancel()

	require.Eventually(t, func() bool { return ProxiedClientGone(ctx) }, time.Second, time.Millisecond)
	assert.NoError(t, ctx.Request.Context().Err(), "an explicit continue survives the switched-off global default")

	PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1_000, CompletionTokens: 200, TotalTokens: 1_200}, nil)

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(lastConsumeLog(t).Other, &other))
	adminInfo, _ := other["admin_info"].(map[string]any)
	policy, _ := adminInfo["client_disconnect_policy"].(map[string]any)
	assert.Equal(t, "continue", policy["effective"])
	assert.Equal(t, dto.ClientDisconnectModeContinue, policy["mode"])
	assert.Equal(t, "channel", policy["source"])
	assert.EqualValues(t, 60, policy["max_run_seconds"])
}

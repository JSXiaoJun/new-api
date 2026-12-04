package service

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

const (
	detachedClientWriterKey  = "detached_client_writer"
	clientDisconnectStateKey = "client_disconnect_state"

	clientDisconnectEffectiveKey = "client_disconnect_effective"
	clientDisconnectSourceKey    = "client_disconnect_source"
	clientDisconnectModeKey      = "client_disconnect_mode"
	clientDisconnectMaxRunKey    = "client_disconnect_max_run_seconds"
	clientDisconnectRefundKey    = "client_disconnect_refund"
	clientDisconnectEstimatedKey = "client_disconnect_estimated_input"

	clientDisconnectEffectiveContinue = "continue"
	clientDisconnectEffectiveStop     = "stop"
	clientDisconnectSourceChannel     = "channel"
	clientDisconnectSourceGlobal      = "global"
)

// detachedClientWriter keeps a relay running after the client disconnected
// once the request reached the upstream: writes are then discarded and
// reported as successful so handlers keep reading upstream until the real
// usage arrives.
type detachedClientWriter struct {
	gin.ResponseWriter
	clientCtx         context.Context
	relayCtx          context.Context
	viaCloudflare     bool
	writeFailed       atomic.Bool
	truncated         atomic.Bool
	truncatedAtUnixNs atomic.Int64
}

func (w *detachedClientWriter) clientGone() bool {
	return w.writeFailed.Load() || w.clientCtx.Err() != nil
}

func (w *detachedClientWriter) Write(data []byte) (int, error) {
	if w.clientGone() {
		return len(data), nil
	}
	if _, err := w.ResponseWriter.Write(data); err != nil {
		w.writeFailed.Store(true)
	}
	return len(data), nil
}

func (w *detachedClientWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *detachedClientWriter) Flush() {
	if w.clientGone() {
		return
	}
	w.ResponseWriter.Flush()
}

// FlushError ends the search of FlushWriter and http.ResponseController for
// an error-aware writer here, instead of at the connection. A failed write to
// a client that left stays stored in the connection's buffer, so every later
// flush would report it and stop the Gemini, Responses, and other stream
// handlers that end on a write error before the upstream usage arrived. Once
// the client is gone a flush succeeds without doing anything.
func (w *detachedClientWriter) FlushError() error {
	if w.clientGone() {
		return nil
	}
	w.ResponseWriter.Flush()
	var writer http.ResponseWriter = w.ResponseWriter
	for {
		if flusher, ok := writer.(interface{ FlushError() error }); ok {
			if flusher.FlushError() != nil {
				w.writeFailed.Store(true)
			}
			return nil
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		writer = unwrapper.Unwrap()
	}
}

// CloseNotify follows the relay context rather than the client connection so
// handlers built on gin's c.Stream keep reading upstream after a truncation.
func (w *detachedClientWriter) CloseNotify() <-chan bool {
	notify := make(chan bool, 1)
	context.AfterFunc(w.relayCtx, func() { notify <- true })
	return notify
}

func (w *detachedClientWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// clientDisconnectState tracks the inbound client connection of one request so
// the channel policy can decide, right before the upstream call, whether a
// client disconnect keeps the relay running.
type clientDisconnectState struct {
	clientCtx     context.Context
	viaCloudflare bool

	mu             sync.Mutex
	detached       bool
	originalWriter gin.ResponseWriter
	cancel         context.CancelFunc
	stopWatch      func() bool
}

// ClientDisconnectPolicy is the resolved decision for one channel: an explicit
// channel mode wins over the global default, and a channel that leaves it unset
// follows the global default.
type ClientDisconnectPolicy struct {
	Mode   string
	Source string
	MaxRun time.Duration
}

// Continues reports whether a request of this shape keeps reading the upstream
// after its client disconnects. The modes differ per request shape exactly as
// the official gateways do:
//   - continue: both shapes keep reading;
//   - newapi: both shapes stop, because official new-api ties its upstream call
//     to the client connection;
//   - sub2api: a stream keeps reading, while a non-stream request is cancelled
//     and refunded.
func (p ClientDisconnectPolicy) Continues(isStream bool) bool {
	switch p.Mode {
	case dto.ClientDisconnectModeNewAPI:
		return false
	case dto.ClientDisconnectModeSub2API:
		return isStream
	default:
		return true
	}
}

// ClientDisconnectPolicyInfo is the applied policy recorded in the consume
// log's admin_info, so an administrator can trace which source decided a
// request.
type ClientDisconnectPolicyInfo struct {
	Mode          string `json:"mode,omitempty"`
	Effective     string `json:"effective"`
	Source        string `json:"source"`
	MaxRunSeconds int    `json:"max_run_seconds,omitempty"`
}

// DetachProxiedClientCancellation registers the inbound client connection for
// the request. Nothing is detached yet: whether a client disconnect keeps the
// relay running depends on the channel, which is only known once a channel is
// selected, so BeginUpstreamRequest applies the policy right before the
// upstream call.
//
// The returned release func must be called when the request ends.
func DetachProxiedClientCancellation(c *gin.Context) func() {
	if c == nil || c.Request == nil || c.Writer == nil {
		return func() {}
	}
	state := &clientDisconnectState{
		clientCtx:     c.Request.Context(),
		viaCloudflare: c.GetHeader("Cf-Ray") != "",
	}
	c.Set(clientDisconnectStateKey, state)
	return state.release
}

func (s *clientDisconnectState) release() {
	s.mu.Lock()
	stopWatch, cancel := s.stopWatch, s.cancel
	s.stopWatch, s.cancel = nil, nil
	s.mu.Unlock()
	if stopWatch != nil {
		stopWatch()
	}
	if cancel != nil {
		cancel()
	}
}

// ResolveClientDisconnectPolicy decides, from the channel's own mode and the
// global default, whether a request keeps reading upstream after its client
// disconnects. An explicit channel mode overrides the global default; the
// legacy boolean is read for channels saved before modes existed.
func ResolveClientDisconnectPolicy(info *relaycommon.RelayInfo) ClientDisconnectPolicy {
	global := ClientDisconnectPolicy{
		Mode:   DefaultClientDisconnectMode(),
		Source: clientDisconnectSourceGlobal,
		MaxRun: DetachedRelayMaxRun(),
	}
	if info == nil || info.ChannelMeta == nil {
		return global
	}
	mode := info.ChannelOtherSettings.ClientDisconnectMode
	if mode == "" {
		if legacy := info.ChannelOtherSettings.ContinueAfterClientDisconnect; legacy != nil {
			mode = dto.ClientDisconnectModeNewAPI
			if *legacy {
				mode = dto.ClientDisconnectModeContinue
			}
		}
	}
	if mode == "" {
		return global
	}
	resolved := ClientDisconnectPolicy{
		Mode:   mode,
		Source: clientDisconnectSourceChannel,
		MaxRun: global.MaxRun,
	}
	if info.ChannelOtherSettings.ClientDisconnectMaxSeconds > 0 {
		resolved.MaxRun = time.Duration(info.ChannelOtherSettings.ClientDisconnectMaxSeconds) * time.Second
	}
	return resolved
}

// AlignsWithOfficialNewAPI reports whether the channel settles abnormal
// requests exactly like official new-api. Official new-api ties its upstream
// call to the client connection and refunds any request that fails after
// reaching the upstream: a stream that breaks off is not charged the usage the
// upstream reported, and a client that leaves is not charged its estimated
// input.
func AlignsWithOfficialNewAPI(info *relaycommon.RelayInfo) bool {
	return ResolveClientDisconnectPolicy(info).Mode == dto.ClientDisconnectModeNewAPI
}

// DefaultClientDisconnectMode is the mode a channel without its own setting
// follows. The global switch turned off means official new-api alignment; a
// relay that never lets the client disconnect reach the upstream is only the
// explicit "continue" mode.
func DefaultClientDisconnectMode() string {
	if ContinuesAfterClientDisconnect() {
		return dto.ClientDisconnectModeContinue
	}
	return dto.ClientDisconnectModeNewAPI
}

// BeginUpstreamRequest applies the client disconnect policy of the attempt
// that is about to reach the upstream. When the mode keeps reading for this
// request shape, the relay is detached from the inbound connection, so a client
// that leaves no longer cancels the upstream call and the relay settles the
// usage the upstream bills; otherwise the client context stays in place, so a
// disconnect stops the upstream request at once. The policy is resolved again
// for every attempt: a retry onto another channel must not keep the decision
// made for the first one.
func BeginUpstreamRequest(c *gin.Context, info *relaycommon.RelayInfo) {
	policy := ResolveClientDisconnectPolicy(info)
	isStream := info != nil && info.IsStream
	if policy.Continues(isStream) {
		DetachToContinueRead(c, policy)
		return
	}
	if c == nil {
		return
	}
	reattachClientCancellation(c)
	c.Set(clientDisconnectEffectiveKey, clientDisconnectEffectiveStop)
	c.Set(clientDisconnectSourceKey, policy.Source)
	c.Set(clientDisconnectModeKey, policy.Mode)
	c.Set(clientDisconnectMaxRunKey, 0)
	c.Set(clientDisconnectRefundKey, policy.Mode == dto.ClientDisconnectModeSub2API && !isStream)
}

// reattachClientCancellation restores the inbound connection of a request that
// an earlier attempt detached, so the current attempt stops reading when the
// client leaves. It reports whether the relay was detached before.
func reattachClientCancellation(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Writer == nil {
		return false
	}
	value, ok := c.Get(clientDisconnectStateKey)
	state, isState := value.(*clientDisconnectState)
	if !ok || !isState || state == nil {
		return false
	}
	return state.reattach(c)
}

func (s *clientDisconnectState) reattach(c *gin.Context) bool {
	s.mu.Lock()
	if !s.detached {
		s.mu.Unlock()
		return false
	}
	stopWatch, cancel, writer := s.stopWatch, s.cancel, s.originalWriter
	s.detached = false
	s.stopWatch, s.cancel, s.originalWriter = nil, nil, nil
	s.mu.Unlock()
	if stopWatch != nil {
		stopWatch()
	}
	if cancel != nil {
		cancel()
	}
	if writer != nil {
		c.Writer = writer
	}
	c.Request = c.Request.WithContext(s.clientCtx)
	return true
}

// DetachToContinueRead decouples the relay from the inbound connection, the way
// Sub2API detaches its upstream context: once the request has reached the
// upstream, a client disconnect no longer cancels the upstream call. The
// upstream bills a request it already received, whether the user stopped the
// reply, Cloudflare cut an idle connection after about 100 seconds, or a
// downstream gateway hit its stream timeout. Detaching lets the relay read to
// the end and settle the real usage instead of the prompt estimate, which is
// zero when token counting is off and is all an OpenAI-format stream leaves
// before its final usage frame.
//
// It reports whether the relay was detached. A client that left before the
// upstream was contacted leaves the client context in place, so the request is
// not sent and nothing is billed.
func DetachToContinueRead(c *gin.Context, policy ClientDisconnectPolicy) bool {
	if c == nil || c.Request == nil || c.Writer == nil {
		return false
	}
	value, ok := c.Get(clientDisconnectStateKey)
	state, isState := value.(*clientDisconnectState)
	if !ok || !isState || state == nil {
		return false
	}
	if !state.detach(c, policy.MaxRun) {
		return false
	}
	c.Set(clientDisconnectEffectiveKey, clientDisconnectEffectiveContinue)
	c.Set(clientDisconnectSourceKey, policy.Source)
	c.Set(clientDisconnectModeKey, policy.Mode)
	c.Set(clientDisconnectMaxRunKey, int(policy.MaxRun/time.Second))
	// A request that keeps reading is not the Sub2API cancellation case, so a
	// refund recorded by an earlier attempt no longer applies.
	c.Set(clientDisconnectRefundKey, false)
	return true
}

// detach swaps the inbound context and writer for ones that survive a client
// disconnect. It reports whether the relay is detached afterwards: false only
// when the client already left or the request was never registered.
func (s *clientDisconnectState) detach(c *gin.Context, maxRun time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.detached {
		return true
	}
	if s.clientCtx == nil || s.clientCtx.Err() != nil {
		return false
	}
	detachedCtx, cancel := context.WithCancel(context.WithoutCancel(s.clientCtx))
	originalWriter := c.Writer
	writer := &detachedClientWriter{
		ResponseWriter: originalWriter,
		clientCtx:      s.clientCtx,
		relayCtx:       detachedCtx,
		viaCloudflare:  s.viaCloudflare,
	}
	s.detached = true
	s.originalWriter = originalWriter
	s.cancel = cancel
	if maxRun <= 0 {
		maxRun = DetachedRelayMaxRun()
	}
	s.stopWatch = context.AfterFunc(s.clientCtx, func() {
		// The client left after the request reached the upstream: the relay
		// keeps reading at most maxRun, then the upstream call is cancelled.
		writer.truncatedAtUnixNs.Store(time.Now().UnixNano())
		writer.truncated.Store(true)
		timer := time.NewTimer(maxRun)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-detachedCtx.Done():
		}
	})
	c.Writer = writer
	c.Set(detachedClientWriterKey, writer)
	c.Request = c.Request.WithContext(detachedCtx)
	return true
}

// ContinuesAfterClientDisconnect reports whether a request the upstream
// already received keeps running after its client left, so it settles the
// usage the upstream bills.
func ContinuesAfterClientDisconnect() bool {
	return common.CloudflareDisconnectBillingEnabled && billing_setting.ContinueAfterCloudflareTruncation()
}

// DetachedRelayMaxRun bounds how long a relay keeps running after its client
// left.
func DetachedRelayMaxRun() time.Duration {
	if common.CloudflareDisconnectBillingMaxSeconds <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(common.CloudflareDisconnectBillingMaxSeconds) * time.Second
}

// ClientDisconnectStopped reports whether the client disconnected while this
// channel stopped reading the upstream, so the request is settled at the usage
// produced before it left.
func ClientDisconnectStopped(c *gin.Context) bool {
	return c != nil &&
		c.GetString(clientDisconnectEffectiveKey) == clientDisconnectEffectiveStop &&
		ClientRequestCanceled(c)
}

// refundsOnClientDisconnect reports whether a client that stopped this request
// must be refunded in full instead of charged the estimated prompt. The Sub2API
// mode does so for non-stream requests, since Sub2API cancels those before any
// usage exists. A request that fails while its client is still there keeps the
// ordinary failure settlement.
func refundsOnClientDisconnect(c *gin.Context) bool {
	return c != nil && c.GetBool(clientDisconnectRefundKey) && ClientRequestCanceled(c)
}

// AppliedClientDisconnectPolicy returns the disconnect policy applied to the
// request, for the consume log's admin_info.
func AppliedClientDisconnectPolicy(c *gin.Context) (ClientDisconnectPolicyInfo, bool) {
	if c == nil {
		return ClientDisconnectPolicyInfo{}, false
	}
	effective := c.GetString(clientDisconnectEffectiveKey)
	if effective == "" {
		return ClientDisconnectPolicyInfo{}, false
	}
	return ClientDisconnectPolicyInfo{
		Mode:          c.GetString(clientDisconnectModeKey),
		Effective:     effective,
		Source:        c.GetString(clientDisconnectSourceKey),
		MaxRunSeconds: c.GetInt(clientDisconnectMaxRunKey),
	}, true
}

// ProxiedClientGone reports whether the client of a detached request
// disconnected after the request reached the upstream and the relay kept
// running.
func ProxiedClientGone(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, ok := c.Get(detachedClientWriterKey)
	if !ok {
		return false
	}
	writer, ok := value.(*detachedClientWriter)
	return ok && writer.truncated.Load()
}

// detachedClientBilledMessage is the log line of a detached request that was
// charged its actual usage after the client disconnected.
func detachedClientBilledMessage(c *gin.Context) *common.Message {
	if value, ok := c.Get(detachedClientWriterKey); ok {
		if writer, ok := value.(*detachedClientWriter); ok && writer.viaCloudflare {
			return common.NewMessage("Client disconnected through Cloudflare after the upstream finished, billed by actual usage")
		}
	}
	return common.NewMessage("Client disconnected after the request reached the upstream; the upstream finished and was billed by actual usage")
}

// proxiedClientGoneAt returns when the client connection of a detached
// request was cut.
func proxiedClientGoneAt(c *gin.Context) (time.Time, bool) {
	if c == nil {
		return time.Time{}, false
	}
	value, ok := c.Get(detachedClientWriterKey)
	if !ok {
		return time.Time{}, false
	}
	writer, ok := value.(*detachedClientWriter)
	if !ok || !writer.truncated.Load() {
		return time.Time{}, false
	}
	return time.Unix(0, writer.truncatedAtUnixNs.Load()), true
}

// ClientRequestCanceled reports whether the inbound client connection is gone.
func ClientRequestCanceled(c *gin.Context) bool {
	return c != nil && c.Request != nil && (c.Request.Context().Err() != nil || ProxiedClientGone(c))
}

// upstreamBilledFailureKey marks a failed request settled at the usage its
// upstream reported before failing.
const upstreamBilledFailureKey = "upstream_billed_failure"

// ChargesUpstreamBilledFailure reports whether a failed request is charged the
// usage the upstream reported before it broke off the response, as the
// upstream (Sub2API and other gateways) bills it: a Claude stream reports its
// input and cache reads in message_start, and a Gemini stream reports usage in
// every frame. This holds whether or not the client is still there, since the
// reported usage is what the upstream bills either way. Per-call priced and
// free models, safety-policy blocks that are free by setting, and channels
// aligned with official new-api (which refunds a failure in full) are refunded.
func ChargesUpstreamBilledFailure(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info == nil || info.Billing == nil || info.ChannelMeta == nil ||
		AlignsWithOfficialNewAPI(info) || info.PriceData.UsePrice || info.PriceData.FreeModel || policyBlockIsFree(info) {
		return false
	}
	usage := info.UpstreamAttempt().ReportedUsage()
	return usage != nil && (usage.PromptTokens > 0 || usage.CompletionTokens > 0 ||
		usage.PromptTokensDetails.CachedTokens > 0 || usage.PromptTokensDetails.CachedCreationTokens > 0)
}

// MarkUpstreamBilledFailure records that the final attempt's failure is
// settled like upstream, so the request gets an ordinary consume log and no
// user-visible error log. Call it only once no retry follows.
func MarkUpstreamBilledFailure(c *gin.Context) {
	if c != nil {
		c.Set(upstreamBilledFailureKey, true)
	}
}

// SettleUpstreamBilledFailure charges a failed request the usage its final
// attempt reported (see ChargesUpstreamBilledFailure) and returns true when
// the session was settled. The consume log reads like a successful request to
// its user; the failure is kept for admins.
func SettleUpstreamBilledFailure(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if refundsOnClientDisconnect(c) || !ChargesUpstreamBilledFailure(c, info) {
		return false
	}
	MarkUpstreamBilledFailure(c)
	// The upstream answered and billed this usage, so no failure waiver
	// applies to it.
	c.Set(abnormalChargeCaseKey, abnormalChargeNone)
	PostTextConsumeQuota(c, info, info.UpstreamAttempt().ReportedUsage(), nil)
	return true
}

// upstreamBilledFailure reports whether the request is settled as a failure
// charged like upstream.
func upstreamBilledFailure(c *gin.Context) bool {
	return c != nil && c.GetBool(upstreamBilledFailureKey)
}

// SettleClientDisconnectBilling handles a relay that failed because the client
// disconnected after the request had already been sent upstream (non-stream
// requests, or streams cancelled before the first byte). Upstream providers
// usually bill the processed input even when the call is cancelled, so instead
// of refunding the whole reservation this settles the estimated prompt tokens.
// Channels aligned with official new-api keep official behavior: the whole
// reservation is refunded instead.
//
// A stream that already produced output is settled by its handler, which
// reports the usage it received, before this fallback runs; here no output was
// produced, so the prompt estimate is the whole charge.
//
// It returns true when the session was settled. Callers should still invoke
// Billing.Refund afterwards; Refund is a no-op on a settled session and acts
// as a fallback if settlement did not complete.
//
// Per-call priced and free models keep the previous full-refund behavior,
// since there is no token count to charge proportionally.
func SettleClientDisconnectBilling(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if refundsOnClientDisconnect(c) {
		// Sub2API alignment: a non-stream request it cancelled was never billed.
		return false
	}
	if info == nil || info.Billing == nil || info.ChannelMeta == nil || !ClientRequestCanceled(c) {
		return false
	}
	if AlignsWithOfficialNewAPI(info) {
		// Official new-api cancels the upstream call with the client and refunds
		// the request instead of charging its estimated input.
		return false
	}
	// MarkUpstreamStart is only called right before the upstream HTTP call,
	// so a zero start time means nothing reached the provider.
	if info.UpstreamStartTime.IsZero() {
		return false
	}
	if info.PriceData.UsePrice || info.PriceData.FreeModel {
		return false
	}
	promptTokens := info.GetEstimatePromptTokens()
	if promptTokens <= 0 {
		return false
	}
	chargeCase := classifyAbnormalCharge(c, info)
	if chargeCase == abnormalChargeNone {
		// The relay failed only because the client left, so the attempt still
		// tells which side of the response the client left from.
		chargeCase = abnormalChargeClientBeforeResponse
		if info.UpstreamAttempt().Responded() {
			chargeCase = abnormalChargeClientDuringResponse
		}
	}
	if chargeCase == abnormalChargeUpstreamBeforeResponse {
		// Upstream failed before answering; the client leaving afterwards does
		// not make that billable.
		return false
	}
	// Settlement reads the case back and decides the waiver itself.
	c.Set(abnormalChargeCaseKey, chargeCase)
	// This fallback charges the prompt estimate, not usage the upstream
	// reported, so the consume log must not claim produced usage.
	c.Set(clientDisconnectEstimatedKey, true)
	usage := &dto.Usage{
		PromptTokens: promptTokens,
		InputTokens:  promptTokens,
		TotalTokens:  promptTokens,
	}
	var content []*common.Message
	if waived, _ := abnormalChargeWaiver(info, chargeCase); !waived {
		content = append(content, common.NewMessage("Client disconnected after the request reached the upstream, billed by the estimated input"))
	}
	PostTextConsumeQuota(c, info, usage, content)
	return true
}

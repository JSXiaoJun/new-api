package service

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

// abnormalChargeCase is the billing situation of a request that did not end
// normally. A failure before the response started is always refunded.
type abnormalChargeCase int

const (
	abnormalChargeNone abnormalChargeCase = iota
	abnormalChargeClientBeforeResponse
	abnormalChargeClientDuringResponse
	abnormalChargeUpstreamDuringResponse
	abnormalChargeUpstreamBeforeResponse
)

const abnormalChargeCaseKey = "abnormal_charge_case"

// classifyAbnormalCharge reads the tracked upstream attempt. A request whose
// attempt is not tracked is treated as normal so it keeps today's charge.
func classifyAbnormalCharge(c *gin.Context, info *relaycommon.RelayInfo) abnormalChargeCase {
	if c != nil {
		if value, ok := c.Get(abnormalChargeCaseKey); ok {
			if chargeCase, ok := value.(abnormalChargeCase); ok {
				return chargeCase
			}
		}
	}
	attempt := info.UpstreamAttempt()
	if attempt == nil {
		return abnormalChargeNone
	}
	termination := info.Termination()
	// A Sub2API-aligned channel bills only what its upstream reports, so when
	// the upstream broke the response off, that decides the case even though
	// the client had already left the relay, which kept reading.
	upstreamEndedSub2API := termination != nil && termination.EndedBy == relaycommon.TerminationEndedByUpstream &&
		ResolveClientDisconnectPolicy(info).Mode == dto.ClientDisconnectModeSub2API
	// A Cloudflare-truncated relay keeps running, so the attempt itself ends
	// normally; the moment the client left decides the case.
	if goneAt, gone := proxiedClientGoneAt(c); gone && !upstreamEndedSub2API {
		if attempt.RespondedBefore(goneAt) {
			return abnormalChargeClientDuringResponse
		}
		return abnormalChargeClientBeforeResponse
	}
	if termination == nil {
		return abnormalChargeNone
	}
	receiving := termination.Phase == relaycommon.TerminationPhaseReceiving
	switch {
	case termination.EndedBy == relaycommon.TerminationEndedByClient && receiving:
		return abnormalChargeClientDuringResponse
	case termination.EndedBy == relaycommon.TerminationEndedByClient:
		return abnormalChargeClientBeforeResponse
	case receiving:
		return abnormalChargeUpstreamDuringResponse
	default:
		return abnormalChargeUpstreamBeforeResponse
	}
}

// policyBlockIsFree reports whether upstream refused the request by a safety
// policy while charge_policy_block is off, so nothing may be charged for it.
func policyBlockIsFree(info *relaycommon.RelayInfo) bool {
	return info != nil && !billing_setting.ChargePolicyBlock() && info.StreamStatus.PolicyBlockCode() != ""
}

// abnormalChargeWaiver reports whether settlement must drop the charge and
// the log line explaining why. A request upstream refused by a safety policy
// is free unless charge_policy_block is on. A request that failed before
// upstream responded produced nothing to bill and is refunded in full. A
// Sub2API-aligned channel also leaves a response its upstream broke off before
// producing output uncharged, since such a response never delivered the usage
// Sub2API bills; the same holds when a response that did not finish completed
// its usage only from a local estimate, which the upstream never reported and
// therefore never billed. outputTokens is the output the settlement prices.
// Anything else is charged the usage it produced.
func abnormalChargeWaiver(info *relaycommon.RelayInfo, chargeCase abnormalChargeCase, outputTokens int, usageEstimated bool) (bool, *common.Message) {
	if policyBlockIsFree(info) {
		return true, common.NewMessage("Not charged: upstream blocked the request by a safety policy")
	}
	if chargeCase == abnormalChargeUpstreamBeforeResponse {
		return true, common.NewMessage("Not charged: upstream or the gateway failed before responding")
	}
	if chargeCase == abnormalChargeUpstreamDuringResponse && outputTokens == 0 &&
		ResolveClientDisconnectPolicy(info).Mode == dto.ClientDisconnectModeSub2API {
		return true, common.NewMessage("Not charged: upstream interrupted the response before producing output")
	}
	if usageEstimated && info != nil && info.StreamStatus != nil &&
		info.StreamStatus.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) &&
		ResolveClientDisconnectPolicy(info).Mode == dto.ClientDisconnectModeSub2API {
		return true, common.NewMessage("Not charged: upstream did not report usage for the interrupted response")
	}
	return false, nil
}

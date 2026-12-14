package controller

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// Epay QR guard HTTP layer: the scanned /pay/g/<token> entry, the desktop
// dialog's refresh, and the eight-digit confirmation handshake. The token rules
// live in model/epay_qr_token.go.
const epayQRSessionCookie = "qr_session"

var errEpayQRRefreshLimit = errors.New("二维码刷新次数已达上限，请取消订单后重新下单")

// epayQRScanPage is what a refused scan shows. It is one self-contained page
// on purpose: the phone that scanned is often on a slow mobile network, and the
// single page app would have to download and boot before it could say the code
// is dead.
var epayQRScanPage = template.Must(template.New("epay-qr-scan").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="robots" content="noindex,nofollow">
  <title>{{.Title}}</title>
  <style>
    :root { font-family: system-ui, -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif; }
    body { margin: 0; min-height: 100vh; display: grid; place-items: center; padding: 24px; background: #f7f8fa; color: #1f2329; }
    main { width: min(100%, 420px); text-align: center; }
    h1 { margin: 0 0 12px; font-size: 20px; }
    p { margin: 0; color: #646a73; font-size: 15px; line-height: 1.6; }
  </style>
</head>
<body>
  <main>
    <h1>{{.Title}}</h1>
    <p>{{.Message}}</p>
  </main>
</body>
</html>`))

// epayQRGuardApplies reports whether an order's QR code is wrapped by a token.
func epayQRGuardApplies(topUp *model.TopUp) bool {
	if topUp == nil || topUp.PaymentProvider != model.PaymentProviderEpay {
		return false
	}
	if topUp.Status != common.TopUpStatusPending {
		return false
	}
	return operation_setting.GetEpayQRGuard().Enabled &&
		operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod)
}

// epayQRCodeURL is what the QR code holds: our backend entry, never the gateway
// link. The callback address is used instead of the page domain so an external
// frontend (FRONTEND_BASE_URL) cannot break the scan. It points at the /go route
// so the phone does one small server redirect: loading the single page app
// first would leave a payer on a slow network staring at a blank screen before
// the gateway is ever reached. The page itself is still used for the expired
// and confirmation states, which /go sends back to it.
func epayQRCodeURL(token string) string {
	return strings.TrimSuffix(service.GetCallbackAddress(), "/") + "/pay/g/" + token + "/go"
}

// epayQRCodePayload is the desktop dialog's view of one order's QR code.
func epayQRCodePayload(topUp *model.TopUp, token *model.EpayQRToken, refreshCount int64, guard operation_setting.EpayQRGuard) gin.H {
	now := common.GetTimestamp()
	payload := gin.H{
		"trade_no":               topUp.TradeNo,
		"payment_method":         topUp.PaymentMethod,
		"expires_at":             model.EpayOrderExpiresAt(topUp.CreateTime),
		"qrcode_ttl_seconds":     guard.TTLSeconds,
		"qrcode_auto_refresh":    guard.AutoRefresh,
		"qrcode_refreshed_count": refreshCount,
	}
	if token == nil {
		payload["qrcode"] = ""
		payload["qrcode_expires_at"] = 0
		payload["qrcode_refresh_in"] = 0
		return payload
	}
	refreshIn := token.ExpiresAt - now
	if refreshIn < 0 {
		refreshIn = 0
	}
	payload["qrcode"] = epayQRCodeURL(token.Token)
	payload["qrcode_expires_at"] = token.ExpiresAt
	payload["qrcode_refresh_in"] = refreshIn
	return payload
}

// currentEpayQRToken returns the order's live token, or nil when the dialog
// should ask for a refresh. It never creates a token: only checkout and the
// explicit refresh call do, so an idle dialog cannot burn the refresh budget.
func currentEpayQRToken(topUp *model.TopUp) *model.EpayQRToken {
	token, err := model.GetEpayQRTokenForTrade(topUp.TradeNo)
	if err != nil || token == nil {
		return nil
	}
	switch token.Status {
	case model.EpayQRTokenStatusActive, model.EpayQRTokenStatusConsumed,
		model.EpayQRTokenStatusPendingConfirm, model.EpayQRTokenStatusConfirmed:
	default:
		return nil
	}
	if common.GetTimestamp() > token.ExpiresAt {
		return nil
	}
	return token
}

// issueEpayQRCodeToken rotates the order's token and returns the new one.
func issueEpayQRCodeToken(topUp *model.TopUp) (*model.EpayQRToken, int64, error) {
	guard := operation_setting.GetEpayQRGuard()
	count, err := model.CountEpayQRTokenRefreshes(topUp.TradeNo)
	if err != nil {
		return nil, 0, err
	}
	if guard.RefreshLimitReached(count) {
		return nil, count, errEpayQRRefreshLimit
	}
	token, err := model.CreateEpayQRToken(topUp.TradeNo, topUp.UserId, topUp.PaymentMethod, guard.TTLSeconds)
	if err != nil {
		return nil, count, err
	}
	return token, count + 1, nil
}

// ensureEpayQRSession returns the anonymous scanner session id from the cookie,
// creating and setting one when the device has none.
func ensureEpayQRSession(c *gin.Context) string {
	if id, err := c.Cookie(epayQRSessionCookie); err == nil && id != "" {
		return id
	}
	id, err := model.GenerateEpayQRSessionId()
	if err != nil {
		id = common.GetRandomString(32)
	}
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(epayQRSessionCookie, id, int(model.EpayQRSessionSeconds), "/", "", secure, true)
	return id
}

// epayQRHandshakeOn reports whether a scan needs the eight-digit desktop
// approval. That handshake is the only reason a code is bound to one scanner
// session; without it a code is just a deadline-bound alias of the order link.
func epayQRHandshakeOn(guard operation_setting.EpayQRGuard) bool {
	return guard.Enabled && guard.ConfirmEnabled
}

// EpayQRTokenSession is the landing page's first call: bind or check the
// scanner session and tell the page what to do next.
func EpayQRTokenSession(c *gin.Context) {
	rawToken := strings.TrimSpace(c.Param("token"))
	guard := operation_setting.GetEpayQRGuard()
	if !epayQRHandshakeOn(guard) {
		link, err := model.ResolveEpayQRScanLink(rawToken, common.GetTimestamp())
		if err != nil {
			epayQRExpiredResponse(c, rawToken)
			return
		}
		common.ApiSuccess(c, gin.H{"state": model.EpayQREntryRedirect, "link": link})
		return
	}
	session := ensureEpayQRSession(c)
	entry, err := model.OpenEpayQRToken(rawToken, model.HashEpayQRSession(session), c.ClientIP(), true)
	if err != nil {
		epayQRExpiredResponse(c, rawToken)
		return
	}
	epayQREntryResponse(c, entry)
}

// EpayQRTokenGo is the scanned entry. Without the confirm handshake it answers
// any scanner with the order's gateway link, so an app that fetched the link to
// build its preview card cannot consume it on the payer's behalf. With the
// handshake on, the first scanner owns the code and every other device goes
// through the landing page to be approved.
func EpayQRTokenGo(c *gin.Context) {
	rawToken := strings.TrimSpace(c.Param("token"))
	guard := operation_setting.GetEpayQRGuard()
	if !epayQRHandshakeOn(guard) {
		link, err := model.ResolveEpayQRScanLink(rawToken, common.GetTimestamp())
		if err != nil {
			epayQRScanRefused(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, link)
		return
	}
	session := ensureEpayQRSession(c)
	entry, err := model.OpenEpayQRToken(rawToken, model.HashEpayQRSession(session), c.ClientIP(), true)
	if err == nil && entry.State == model.EpayQREntryRedirect {
		if topUp := model.GetTopUpByTradeNo(entry.Token.TradeNo); topUp != nil &&
			topUp.Status == common.TopUpStatusPending && strings.TrimSpace(topUp.QRCode) != "" {
			c.Header("Cache-Control", "no-store")
			c.Redirect(http.StatusFound, topUp.QRCode)
			return
		}
	}
	c.Redirect(http.StatusFound, "/pay/g/"+rawToken)
}

// epayQRScanRefused answers a scan that cannot pay, with plain text the payer
// can read on their phone.
func epayQRScanRefused(c *gin.Context, err error) {
	logger.LogWarn(c.Request.Context(), common.LogText("epay qr scan refused ip=%s reason=%q", c.ClientIP(), err.Error()))
	title, message := "二维码已失效", "请在电脑上刷新二维码后重新扫码。"
	if errors.Is(err, model.ErrEpayQRTopUpClosed) {
		title, message = "订单已结束", "这个订单已经支付或已取消，不需要再付款。"
	}
	var page bytes.Buffer
	if pageErr := epayQRScanPage.Execute(&page, struct {
		Title   string
		Message string
	}{Title: title, Message: message}); pageErr != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Robots-Tag", "noindex")
	c.Data(http.StatusGone, "text/html; charset=utf-8", page.Bytes())
}

// EpayQRTokenState lets the scanning device poll for the desktop approval.
func EpayQRTokenState(c *gin.Context) {
	rawToken := strings.TrimSpace(c.Param("token"))
	session := ensureEpayQRSession(c)
	state, token, err := model.EpayQRSessionState(rawToken, model.HashEpayQRSession(session))
	if err != nil || token == nil {
		epayQRExpiredResponse(c, rawToken)
		return
	}
	epayQREntryResponse(c, &model.EpayQRTokenEntry{Token: token, State: state})
}

// EpayQRTokenConfirm lets the scanning device redeem the code itself, for a
// user who types the code shown on the phone into the phone page.
func EpayQRTokenConfirm(c *gin.Context) {
	rawToken := strings.TrimSpace(c.Param("token"))
	session := ensureEpayQRSession(c)
	var req struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Code) == "" {
		common.ApiErrorMsg(c, "请输入确认码")
		return
	}
	if _, err := model.ConfirmEpayQRToken(rawToken, model.HashEpayQRSession(session), req.Code); err != nil {
		epayQRConfirmError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"state": model.EpayQREntryRedirect})
}

// ConfirmUserTopUpQR is the desktop confirmation: the logged-in owner types the
// eight-digit code shown on the phone to approve that pending scan.
func ConfirmUserTopUpQR(c *gin.Context) {
	var req struct {
		TradeNo string `json:"trade_no"`
		Code    string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TradeNo) == "" {
		common.ApiErrorMsg(c, "未提供支付单号")
		return
	}
	topUp := model.GetTopUpByTradeNo(strings.TrimSpace(req.TradeNo))
	if topUp == nil || topUp.UserId != c.GetInt("id") || topUp.PaymentProvider != model.PaymentProviderEpay {
		c.JSON(http.StatusNotFound, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}
	if topUp.Status != common.TopUpStatusPending {
		common.ApiErrorMsg(c, "订单已结束，无法确认")
		return
	}
	token, err := model.GetEpayQRTokenForTrade(topUp.TradeNo)
	if err != nil {
		common.ApiErrorMsg(c, "没有待确认的手机请求")
		return
	}
	if _, err := model.ConfirmEpayQRToken(token.Token, "", req.Code); err != nil {
		epayQRConfirmError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"state": model.EpayQREntryRedirect})
}

// restoreEpayQRCode fills in the gateway code of a pending order that never
// stored one, so a reloaded page can still offer something to pay with. The
// token guard only wraps an already stored link, so this must run first.
func restoreEpayQRCode(c *gin.Context, topUp *model.TopUp) {
	callbackAddress := service.GetCallbackAddress()
	returnURL, _ := url.Parse(paymentReturnPath(epayResultPath))
	notifyURL, _ := url.Parse(callbackAddress + "/api/user/epay/notify")
	qrCode, err := requestEpayQRCode(
		c.Request.Context(),
		topUp.PaymentMethod,
		topUp.TradeNo,
		"TUC",
		strconv.FormatFloat(topUp.Money, 'f', 2, 64),
		notifyURL.String(),
		returnURL.String(),
		c.ClientIP(),
	)
	if err != nil {
		logger.LogWarn(c.Request.Context(), common.LogText("易支付 恢复二维码失败 trade_no=%s user_id=%d error=%q", topUp.TradeNo, topUp.UserId, err.Error()))
		return
	}
	topUp.QRCode = qrCode
	if saveErr := model.UpdateEpayQRCode(topUp.TradeNo, qrCode); saveErr != nil {
		logger.LogWarn(c.Request.Context(), common.LogText("易支付 恢复二维码保存失败 trade_no=%s error=%q", topUp.TradeNo, saveErr.Error()))
	}
}

// RefreshUserTopUpQR rotates the order's token: the stored gateway link stays
// valid, only our entry code changes. An order that lost its gateway code is
// recovered first so the refresh still produces something scannable.
func RefreshUserTopUpQR(c *gin.Context) {
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TradeNo) == "" {
		common.ApiErrorMsg(c, "未提供支付单号")
		return
	}
	topUp := model.GetTopUpByTradeNo(strings.TrimSpace(req.TradeNo))
	if topUp == nil || topUp.UserId != c.GetInt("id") || topUp.PaymentProvider != model.PaymentProviderEpay {
		c.JSON(http.StatusNotFound, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}
	if !epayQRGuardApplies(topUp) {
		common.ApiErrorMsg(c, "订单已结束，无法刷新二维码")
		return
	}
	if strings.TrimSpace(topUp.QRCode) == "" {
		restoreEpayQRCode(c, topUp)
	}
	if strings.TrimSpace(topUp.QRCode) == "" {
		common.ApiErrorMsg(c, "二维码尚未生成，请稍后重试或取消订单")
		return
	}
	token, count, err := issueEpayQRCodeToken(topUp)
	if err != nil {
		if errors.Is(err, errEpayQRRefreshLimit) {
			common.ApiErrorMsg(c, err.Error())
			return
		}
		logger.LogError(c.Request.Context(), common.LogText("易支付 刷新二维码失败 trade_no=%s user_id=%d error=%q", topUp.TradeNo, topUp.UserId, err.Error()))
		common.ApiErrorMsg(c, "刷新失败，请重试")
		return
	}
	common.ApiSuccess(c, epayQRCodePayload(topUp, token, count, operation_setting.GetEpayQRGuard()))
}

// GetPendingQRTopUp restores the wallet page's unpaid QR order. It reuses a
// live token and only issues one when none exists yet.
func GetPendingQRTopUp(c *gin.Context) {
	topUp, err := model.GetPendingEpayQRTopUp(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if topUp == nil {
		common.ApiSuccess(c, nil)
		return
	}
	// Checkout may have failed before the gateway handed back a code. Re-ask
	// once so a reloaded wallet page can still pay this order; when that fails
	// too, the card still offers the cancel action that unblocks checkout.
	if strings.TrimSpace(topUp.QRCode) == "" {
		restoreEpayQRCode(c, topUp)
	}
	guard := operation_setting.GetEpayQRGuard()
	if !epayQRGuardApplies(topUp) {
		common.ApiSuccess(c, gin.H{
			"trade_no":       topUp.TradeNo,
			"payment_method": topUp.PaymentMethod,
			"money":          topUp.Money,
			"qrcode":         topUp.QRCode,
			"expires_at":     model.EpayOrderExpiresAt(topUp.CreateTime),
		})
		return
	}
	count, err := model.CountEpayQRTokenRefreshes(topUp.TradeNo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := currentEpayQRToken(topUp)
	payload := epayQRCodePayload(topUp, token, count, guard)
	payload["money"] = topUp.Money
	if token == nil {
		if guard.RefreshLimitReached(count) {
			payload["state"] = "refresh_limit_reached"
		} else {
			payload["state"] = "refresh_needed"
		}
	} else {
		payload["state"] = "active"
	}
	common.ApiSuccess(c, payload)
}

// epayQREntryResponse answers a landing-page call with what to render.
func epayQREntryResponse(c *gin.Context, entry *model.EpayQRTokenEntry) {
	now := common.GetTimestamp()
	payload := gin.H{"state": entry.State}
	var topUp *model.TopUp
	if entry.Token != nil {
		topUp = model.GetTopUpByTradeNo(entry.Token.TradeNo)
	}
	if topUp != nil {
		payload["payment_method"] = topUp.PaymentMethod
		payload["money"] = topUp.Money
		payload["order_expires_in"] = max(model.EpayOrderExpiresAt(topUp.CreateTime)-now, 0)
	}
	switch entry.State {
	case model.EpayQREntryRedirect:
		if topUp == nil || strings.TrimSpace(topUp.QRCode) == "" || topUp.Status != common.TopUpStatusPending {
			epayQRExpiredResponse(c, "")
			return
		}
		payload["link"] = topUp.QRCode
	case model.EpayQREntryWaiting:
		payload["expires_in"] = max(entry.Token.ConfirmExpiresAt-now, 0)
	case model.EpayQREntryConfirmRequired:
		payload["confirm_code"] = entry.Token.ConfirmCode
		payload["expires_in"] = max(entry.Token.ConfirmExpiresAt-now, 0)
	}
	common.ApiSuccess(c, payload)
}

// epayQRExpiredResponse is the single outward answer for every refused token,
// so a probe cannot tell "missing" from "expired" or "belongs elsewhere".
func epayQRExpiredResponse(c *gin.Context, rawToken string) {
	payload := gin.H{"state": "expired"}
	if rawToken != "" {
		if token, err := model.GetEpayQRTokenByToken(rawToken); err == nil && token != nil {
			if topUp := model.GetTopUpByTradeNo(token.TradeNo); topUp != nil {
				payload["payment_method"] = topUp.PaymentMethod
				payload["money"] = topUp.Money
			}
		}
	}
	common.ApiSuccess(c, payload)
}

func epayQRConfirmError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrEpayQRTokenConfirmInvalid):
		common.ApiErrorMsg(c, "确认码不正确")
	case errors.Is(err, model.ErrEpayQRTokenExpired):
		common.ApiErrorMsg(c, "确认码已过期，请在电脑上刷新二维码")
	default:
		common.ApiErrorMsg(c, "确认失败，请在电脑上重新获取确认码")
	}
}

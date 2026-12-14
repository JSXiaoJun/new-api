package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
)

func GetTopUpInfo(c *gin.Context) {
	complianceConfirmed := operation_setting.IsPaymentComplianceConfirmed()

	// 获取支付方式
	payMethods := operation_setting.PayMethods
	if !complianceConfirmed {
		payMethods = []map[string]string{}
	}

	// 如果启用了 Stripe 支付，添加到支付方法列表
	if isStripeTopUpEnabled() {
		// 检查是否已经包含 Stripe
		hasStripe := false
		for _, method := range payMethods {
			if method["type"] == "stripe" {
				hasStripe = true
				break
			}
		}

		if !hasStripe {
			stripeMethod := map[string]string{
				"name":      "Stripe",
				"type":      "stripe",
				"color":     "#635BFF",
				"min_topup": strconv.Itoa(setting.StripeMinTopUp),
			}
			payMethods = append(payMethods, stripeMethod)
		}
	}

	// Waffo Pancake is displayed above the standard Waffo gateway.
	enableWaffoPancake := isWaffoPancakeTopUpEnabled()
	if enableWaffoPancake {
		hasWaffoPancake := false
		for _, method := range payMethods {
			if method["type"] == model.PaymentMethodWaffoPancake {
				hasWaffoPancake = true
				break
			}
		}

		if !hasWaffoPancake {
			payMethods = append(payMethods, map[string]string{
				"name":      "Waffo Pancake",
				"type":      model.PaymentMethodWaffoPancake,
				"color":     "#F97316",
				"min_topup": strconv.Itoa(setting.WaffoPancakeMinTopUp),
			})
		}
	}

	// 如果启用了 Waffo 支付，添加到支付方法列表
	enableWaffo := isWaffoTopUpEnabled()
	if enableWaffo {
		hasWaffo := false
		for _, method := range payMethods {
			if method["type"] == model.PaymentMethodWaffo {
				hasWaffo = true
				break
			}
		}

		if !hasWaffo {
			waffoMethod := map[string]string{
				"name":      "Waffo (Global Payment)",
				"type":      model.PaymentMethodWaffo,
				"color":     "#3B82F6",
				"min_topup": strconv.Itoa(setting.WaffoMinTopUp),
			}
			payMethods = append(payMethods, waffoMethod)
		}
	}

	data := gin.H{
		"enable_online_topup":              isEpayTopUpEnabled(),
		"enable_stripe_topup":              isStripeTopUpEnabled(),
		"enable_creem_topup":               isCreemTopUpEnabled(),
		"enable_waffo_topup":               enableWaffo,
		"enable_waffo_pancake_topup":       enableWaffoPancake,
		"enable_usdt_topup":                usdtVisibleTo(c),
		"enable_redemption":                complianceConfirmed,
		"payment_compliance_confirmed":     complianceConfirmed,
		"payment_compliance_terms_version": operation_setting.CurrentComplianceTermsVersion,
		"waffo_pay_methods": func() any {
			if enableWaffo {
				return setting.GetWaffoPayMethods()
			}
			return nil
		}(),
		"creem_products":          setting.CreemProducts,
		"pay_methods":             payMethods,
		"min_topup":               operation_setting.MinTopUp,
		"stripe_min_topup":        setting.StripeMinTopUp,
		"waffo_min_topup":         setting.WaffoMinTopUp,
		"waffo_pancake_min_topup": setting.WaffoPancakeMinTopUp,
		"amount_options":          operation_setting.GetPaymentSetting().AmountOptions,
		"discount":                operation_setting.GetPaymentSetting().AmountDiscount,
		"bonus":                   operation_setting.GetPaymentSetting().AmountBonus,
		"epay_fee": gin.H{
			"enabled":   operation_setting.GetPaymentSetting().EpayFeeEnabled,
			"threshold": operation_setting.GetPaymentSetting().EpayFeeThreshold,
			"rate":      operation_setting.GetPaymentSetting().EpayFeeRate,
		},
		"topup_link": common.TopUpLink,
		// WeChat/Alipay Epay amounts must be a multiple of base, which is in
		// the unit of the amount the user enters.
		"epay_amount_multiple": gin.H{
			"enabled": operation_setting.GetPaymentSetting().EpayMultipleMinTopUpEnabled,
			"base":    getMinTopup(),
		},
	}
	common.ApiSuccess(c, data)
}

type EpayRequest struct {
	// Amount stays raw so a fractional amount for WeChat/Alipay can be told
	// apart from a malformed request.
	Amount        common.RawMessage `json:"amount"`
	PaymentMethod string            `json:"payment_method"`
}

// epayRequestAmount reads the top-up amount of an Epay checkout. An integer
// literal parses as before. For WeChat/Alipay, any other JSON number yields
// a whole-number or invalid-amount message; for every other method the
// request is rejected as invalid parameters, as it always was.
func epayRequestAmount(raw common.RawMessage, restricted bool) (int64, error) {
	text := strings.TrimSpace(string(raw))
	// A missing or null amount decoded as 0 before the field became raw.
	if text == "" || text == "null" {
		return 0, nil
	}
	if amount, err := strconv.ParseInt(text, 10, 64); err == nil {
		return amount, nil
	}
	if !restricted || common.GetJsonType(raw) != "number" {
		return 0, common.NewMessage("Invalid parameters")
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return 0, common.NewMessage("Invalid parameters")
	}
	if value.Sign() <= 0 {
		return 0, common.NewMessage("Invalid top-up amount")
	}
	if !value.IsInteger() || strings.ContainsAny(text, ".eE") {
		return 0, common.NewMessage("Amount must be a whole number")
	}
	// An integer literal that does not fit in int64.
	return 0, common.NewMessage("Invalid parameters")
}

// epayAmountMultipleBase is the amount a WeChat/Alipay Epay top-up must be a
// multiple of, in the same unit as the amount the user enters, or 0 when the
// rule is off.
func epayAmountMultipleBase() int64 {
	if !operation_setting.GetPaymentSetting().EpayMultipleMinTopUpEnabled {
		return 0
	}
	return max(getMinTopup(), 0)
}

type CancelTopUpRequest struct {
	TradeNo string `json:"trade_no"`
}

type AmountRequest struct {
	Amount int64 `json:"amount"`
}

type epayQRCodeResponse struct {
	Code     interface{} `json:"code"`
	Success  interface{} `json:"success"`
	Message  string      `json:"msg"`
	Message2 string      `json:"message"`
	Error    string      `json:"error"`
	QRCode   string      `json:"qrcode"`
	PayURL   string      `json:"payurl"`
	PayURL2  string      `json:"pay_url"`
	QRURL    string      `json:"qrurl"`
	URL      string      `json:"url"`
	Data     interface{} `json:"data"`
}

type epayQRCodeRejectedError struct {
	message string
}

func (e *epayQRCodeRejectedError) Error() string {
	return e.message
}

func epayResponseValue(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	case map[string]interface{}:
		for _, key := range []string{"qrcode", "qr_code", "payurl", "pay_url", "qrurl", "url", "code_url"} {
			if nested := epayResponseValue(typed[key]); nested != "" {
				return nested
			}
		}
		return ""
	default:
		return ""
	}
}

// epayDeviceJump asks the gateway for its adaptive payment page. A scanned
// code is opened by the payer's phone, and only that page wakes Alipay or
// WeChat into paying; the pc device returns a cashier page that shows a second
// QR code instead.
const epayDeviceJump = "jump"

func epayQRCodeFromResponse(response epayQRCodeResponse) string {
	// The pay URL is preferred: it is the adaptive page, while qrcode may be the
	// desk-side cashier page that cannot pay from a phone.
	for _, value := range []string{
		response.PayURL,
		response.PayURL2,
		response.QRCode,
		response.QRURL,
		response.URL,
	} {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	if data, ok := response.Data.(map[string]interface{}); ok {
		for _, key := range []string{"payurl", "pay_url", "qrcode", "qr_code", "qrurl", "url", "code_url"} {
			if value := epayResponseValue(data[key]); value != "" {
				return value
			}
		}
	}
	if value := epayResponseValue(response.Data); strings.Contains(value, "://") {
		return value
	}
	return ""
}

func epayQRCodeResponseSucceeded(response epayQRCodeResponse, qrCode string) bool {
	code := strings.ToLower(epayResponseValue(response.Code))
	if code == "0" || code == "false" || code == "fail" || code == "error" {
		return false
	}
	if code == "1" || code == "true" || code == "success" || code == "ok" {
		return qrCode != ""
	}
	if success := strings.ToLower(epayResponseValue(response.Success)); success != "" {
		return (success == "1" || success == "true" || success == "success" || success == "ok") && qrCode != ""
	}
	return qrCode != ""
}

type epayOrderQueryResponse struct {
	Code       any    `json:"code"`
	Message    string `json:"msg"`
	OrderState any    `json:"status"`
	TradeNo    any    `json:"trade_no"`
	OutTradeNo any    `json:"out_trade_no"`
	Pid        any    `json:"pid"`
	Money      any    `json:"money"`
	// Buyer is the payer account (WeChat openid / Alipay buyer id). It is only
	// returned by act=order, never by the asynchronous callback.
	Buyer any `json:"buyer"`
}

// epayGatewayOrder is the gateway's own record of an order, as returned by
// the act=order query. It is the authority for whether money was collected.
type epayGatewayOrder struct {
	Paid       bool
	TradeNo    string
	OutTradeNo string
	Pid        string
	Money      string
	Buyer      string
}

var errEpayGatewayOrderUnpaid = errors.New("易支付平台订单未支付")

func GetEpayClient() *epay.Client {
	// The merchant key stays required under RSA: queryEpayOrder confirms every
	// payment with it before credit, and requestEpayQRCode signs with it.
	if operation_setting.PayAddress == "" || operation_setting.EpayId == "" || operation_setting.EpayKey == "" {
		return nil
	}
	config := &epay.Config{
		PartnerID: operation_setting.EpayId,
		Key:       operation_setting.EpayKey,
	}
	if paymentSetting := operation_setting.GetPaymentSetting(); paymentSetting.EpaySignType == operation_setting.EpaySignTypeRSA {
		config.SignType = epay.SignTypeRSA
		config.MerchantPrivateKey = paymentSetting.EpayMerchantPrivateKey
		config.PlatformPublicKey = paymentSetting.EpayPlatformPublicKey
	}
	withUrl, err := epay.NewClient(config, operation_setting.PayAddress)
	if err != nil {
		return nil
	}
	return withUrl
}

// requestEpayQRCode uses the gateway's API order endpoint. The SDK's Purchase
// method only creates a browser form, while the API endpoint returns the link
// the QR code carries.
func requestEpayQRCode(ctx context.Context, paymentMethod, tradeNo, name, money, notifyURL, returnURL, clientIP string) (string, error) {
	baseURL, err := url.Parse(operation_setting.PayAddress)
	if err != nil {
		return "", err
	}
	baseURL.Path = path.Join(baseURL.Path, "/mapi.php")

	params := epay.GenerateParams(map[string]string{
		"pid":          operation_setting.EpayId,
		"type":         paymentMethod,
		"out_trade_no": tradeNo,
		"notify_url":   notifyURL,
		"return_url":   returnURL,
		"name":         name,
		"money":        money,
		"clientip":     clientIP,
		"device":       epayDeviceJump,
		"sign_type":    "MD5",
	}, operation_setting.EpayKey)
	form := url.Values{}
	for key, value := range params {
		form.Set(key, value)
	}

	requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, baseURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	response, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("epay mapi returned HTTP %d", response.StatusCode)
	}

	var payload epayQRCodeResponse
	if err := common.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("解析易支付二维码响应失败: %w", err)
	}
	qrCode := epayQRCodeFromResponse(payload)
	if !epayQRCodeResponseSucceeded(payload, qrCode) {
		if payload.Message == "" {
			payload.Message = payload.Message2
		}
		if payload.Message == "" {
			payload.Message = payload.Error
		}
		if payload.Message == "" {
			payload.Message = "未返回二维码链接"
		}
		return "", &epayQRCodeRejectedError{message: payload.Message}
	}
	if qrCode == "" {
		return "", errors.New("易支付返回成功但缺少二维码链接")
	}
	return qrCode, nil
}

// queryEpayOrder asks the gateway for the authoritative order state. Epay's
// documentation recommends this as a fallback because asynchronous callbacks
// can be delayed or blocked by the merchant's network.
func queryEpayOrder(ctx context.Context, tradeNo string) (*epayGatewayOrder, error) {
	baseURL, err := url.Parse(operation_setting.PayAddress)
	if err != nil {
		return nil, errors.New("易支付支付地址配置错误")
	}
	baseURL.Path = path.Join(baseURL.Path, "/api.php")
	query := baseURL.Query()
	query.Set("act", "order")
	query.Set("pid", operation_setting.EpayId)
	query.Set("key", operation_setting.EpayKey)
	query.Set("out_trade_no", tradeNo)
	baseURL.RawQuery = query.Encode()

	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, baseURL.String(), nil)
	if err != nil {
		return nil, errors.New("易支付订单查询请求构造失败")
	}

	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		// url.Error embeds the request URL, which carries the merchant key.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("易支付订单查询请求失败: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("epay order query returned HTTP %d", response.StatusCode)
	}

	var payload epayOrderQueryResponse
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("解析易支付订单查询响应失败: %w", err)
	}
	if epayResponseValue(payload.Code) != "1" {
		if payload.Message == "" {
			payload.Message = "易支付订单查询失败"
		}
		return nil, errors.New(payload.Message)
	}
	return &epayGatewayOrder{
		Paid:       epayResponseValue(payload.OrderState) == "1",
		TradeNo:    epayResponseValue(payload.TradeNo),
		OutTradeNo: epayResponseValue(payload.OutTradeNo),
		Pid:        epayResponseValue(payload.Pid),
		Money:      epayResponseValue(payload.Money),
		Buyer:      epayResponseValue(payload.Buyer),
	}, nil
}

// confirmEpayGatewayPayment re-checks a payment with the gateway before any
// credit, so a signed callback alone can never add balance. callbackTradeNo is
// the gateway trade number claimed by the callback; pass "" when there is no
// callback (active polling). orderMoney is the local order amount, compared
// with the gateway amount at the two decimals sent when the order was created.
func confirmEpayGatewayPayment(ctx context.Context, tradeNo string, callbackTradeNo string, orderMoney float64) (*epayGatewayOrder, error) {
	order, err := queryEpayOrder(ctx, tradeNo)
	if err != nil {
		return nil, err
	}
	if !order.Paid {
		return nil, errEpayGatewayOrderUnpaid
	}
	if order.OutTradeNo != tradeNo {
		return nil, fmt.Errorf("易支付平台订单号不一致 gateway_out_trade_no=%q", order.OutTradeNo)
	}
	if order.Pid != "" && order.Pid != operation_setting.EpayId {
		return nil, errors.New("易支付平台订单商户号不一致")
	}
	if order.TradeNo == "" {
		return nil, errors.New("易支付平台订单缺少交易号")
	}
	if callbackTradeNo != "" && order.TradeNo != callbackTradeNo {
		return nil, fmt.Errorf("易支付平台交易号与回调不一致 gateway_trade_no=%q callback_trade_no=%q", order.TradeNo, callbackTradeNo)
	}
	gatewayMoney, err := decimal.NewFromString(order.Money)
	if err != nil {
		return nil, fmt.Errorf("易支付平台订单金额无效 gateway_money=%q", order.Money)
	}
	expectedMoney := decimal.RequireFromString(strconv.FormatFloat(orderMoney, 'f', 2, 64))
	if !gatewayMoney.Equal(expectedMoney) {
		return nil, fmt.Errorf("易支付平台订单金额不一致 gateway_money=%s order_money=%s", gatewayMoney.String(), expectedMoney.String())
	}
	return order, nil
}

// getPayMoney returns the yuan amount an Epay order charges the user and the
// surcharge included in it. The surcharge only applies below the configured
// fee threshold; at or above it the merchant bears the gateway fee.
func getPayMoney(amount int64, group string) (payMoney float64, fee float64) {
	dAmount := decimal.NewFromInt(amount)
	// 充值金额以“展示类型”为准：
	// - USD/CNY: 前端传 amount 为金额单位；TOKENS: 前端传 tokens，需要换成 USD 金额
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		dAmount = dAmount.Div(dQuotaPerUnit)
	}

	topupGroupRatio := common.GetTopupGroupRatio(group)
	if topupGroupRatio == 0 {
		topupGroupRatio = 1
	}

	dTopupGroupRatio := decimal.NewFromFloat(topupGroupRatio)
	dPrice := decimal.NewFromFloat(operation_setting.Price)
	// apply optional preset discount by the original request amount (if configured), default 1.0
	discount := 1.0
	if ds, ok := operation_setting.GetPaymentSetting().AmountDiscount[int(amount)]; ok {
		if ds > 0 {
			discount = ds
		}
	}
	dDiscount := decimal.NewFromFloat(discount)

	baseMoney := dAmount.Mul(dPrice).Mul(dTopupGroupRatio).Mul(dDiscount)

	// The gateway takes two decimals, so the surcharge is computed on the
	// amount as it would be sent and the total stays exact at two decimals.
	dFee := operation_setting.EpayTopUpFee(baseMoney.Round(2))
	if dFee.Sign() <= 0 {
		return baseMoney.InexactFloat64(), 0
	}
	return baseMoney.Round(2).Add(dFee).InexactFloat64(), dFee.InexactFloat64()
}

func getMinTopup() int64 {
	minTopup := operation_setting.MinTopUp
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dMinTopup := decimal.NewFromInt(int64(minTopup))
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quota, err := common.WalletQuotaFromDecimalStrict(dMinTopup.Mul(dQuotaPerUnit))
		if err != nil {
			return common.MaxWalletQuota
		}
		minTopup = quota
	}
	return int64(minTopup)
}

func getTopUpQuota(amount int64) (int, error) {
	quota := decimal.NewFromInt(amount)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quota = decimal.NewFromInt(quota.Div(quotaPerUnit).IntPart()).Mul(quotaPerUnit)
	} else {
		quota = quota.Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	}
	return common.WalletQuotaFromDecimalStrict(quota)
}

func getMaxTopUpAmount() int64 {
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
	maxStoredAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(quotaPerUnit).
		Floor()
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		return maxStoredAmount.Add(decimal.NewFromInt(1)).
			Mul(quotaPerUnit).
			Ceil().
			Sub(decimal.NewFromInt(1)).
			IntPart()
	}
	return maxStoredAmount.IntPart()
}

func validateCreditedQuota(quota decimal.Decimal) (int, error) {
	value, err := common.WalletQuotaFromDecimalStrict(quota)
	if err != nil {
		return 0, common.NewMessage("Top-up quota exceeds the range the system can represent")
	}
	if value <= 0 {
		return 0, common.NewMessage("Top-up quota must be greater than 0")
	}
	return value, nil
}

func validateTopUpQuota(amount int64) (int, error) {
	quota, err := getTopUpQuota(amount)
	if err == nil && quota > 0 {
		return quota, nil
	}
	maxAmount := getMaxTopUpAmount()
	if maxAmount > 0 && amount > maxAmount {
		return 0, common.NewMessage("Top-up amount cannot exceed {{max}}", map[string]any{"max": maxAmount})
	}
	return 0, common.NewMessage("Invalid top-up amount")
}

// paymentError answers payment endpoints in their {"message": "error",
// "data": text} shape. When err is or wraps a *common.Message, the response
// also carries message_key and message_params for the web console.
func paymentError(c *gin.Context, err error) {
	body := gin.H{"message": "error", "data": err.Error()}
	var message *common.Message
	if errors.As(err, &message) {
		maps.Copy(body, message.Fields())
	}
	c.JSON(http.StatusOK, body)
}

func rejectInvalidCreditedQuota(c *gin.Context, userId int, quota decimal.Decimal) bool {
	creditedQuota, err := validateCreditedQuota(quota)
	if err == nil {
		err = model.ValidateTopUpQuotaCapacity(userId, creditedQuota)
	}
	if err != nil {
		paymentError(c, err)
		return true
	}
	return false
}

// topUpBonusQuota is the promotional quota an order earns under the current
// bonus tiers. tierAmount is the user-facing amount the tiers are keyed by,
// matching how preset discounts are looked up.
func topUpBonusQuota(tierAmount int64, paidQuota int) (int64, error) {
	percent := operation_setting.TopUpBonusPercent(tierAmount)
	if percent <= 0 || paidQuota <= 0 {
		return 0, nil
	}
	bonus, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(int64(paidQuota)).
			Mul(decimal.NewFromFloat(percent)).
			Div(decimal.NewFromInt(100)).
			Floor(),
	)
	if err != nil {
		return 0, errors.New("充值赠送额度超出系统可表示范围")
	}
	return int64(bonus), nil
}

// resolveTopUpBonusQuota fixes an order's bonus at checkout and rejects the
// checkout when paid plus bonus quota could not be credited at settlement.
func resolveTopUpBonusQuota(c *gin.Context, userId int, tierAmount int64, paidQuota int) (int64, bool) {
	bonus, err := topUpBonusQuota(tierAmount, paidQuota)
	if err == nil && bonus > 0 {
		var total int
		total, err = validateCreditedQuota(decimal.NewFromInt(int64(paidQuota)).Add(decimal.NewFromInt(bonus)))
		if err == nil {
			err = model.ValidateTopUpQuotaCapacity(userId, total)
		}
	}
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": err.Error()})
		return 0, false
	}
	return bonus, true
}

func rejectInvalidTopUpQuota(c *gin.Context, userId int, amount int64) bool {
	creditedQuota, err := validateTopUpQuota(amount)
	if err == nil {
		err = model.ValidateTopUpQuotaCapacity(userId, creditedQuota)
	}
	if err != nil {
		paymentError(c, err)
		return true
	}
	return false
}

func RequestEpay(c *gin.Context) {
	var req EpayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	// The amount-multiple rule and the order-frequency limit only apply to
	// the WeChat and Alipay Epay methods; site-defined Epay methods keep the
	// checks they had before.
	restricted := operation_setting.IsRestrictedEpayPaymentMethod(req.PaymentMethod)
	amount, err := epayRequestAmount(req.Amount, restricted)
	if err != nil {
		paymentError(c, err)
		return
	}
	if restricted && amount <= 0 {
		paymentError(c, common.NewMessage("Invalid top-up amount"))
		return
	}
	if amount < getMinTopup() {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": getMinTopup()}))
		return
	}
	id := c.GetInt("id")
	if restricted {
		// Fast path only: the authoritative count runs again under the user
		// row lock when the order is inserted.
		status, statusErr := model.GetEpayOrderLimitStatus(id)
		if statusErr != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay order limit check failed user_id=%d error=%q", id, statusErr.Error()))
			paymentError(c, common.NewMessage("Failed to create order"))
			return
		}
		if status.Limited {
			paymentError(c, model.EpayOrderLimitMessage(status, common.GetTimestamp()))
			return
		}
		if base := epayAmountMultipleBase(); base > 0 && amount%base != 0 {
			lower := amount / base * base
			paymentError(c, common.NewMessage("Amount must be a multiple of {{min}}. Current {{input}}; enter {{lower}} or {{upper}}.", map[string]any{
				"min": base, "input": amount, "lower": lower, "upper": lower + base,
			}))
			return
		} else if base <= 0 && operation_setting.GetPaymentSetting().EpayMultipleMinTopUpEnabled {
			logger.LogWarn(c.Request.Context(), common.LogText("Epay amount multiple rule skipped because the minimum top-up is not positive min_topup=%d", getMinTopup()))
		}
	}
	if rejectInvalidTopUpQuota(c, id, amount) {
		return
	}

	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	payMoney, fee := getPayMoney(amount, group)
	if payMoney < 0.01 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}

	if !operation_setting.ContainsPayMethod(req.PaymentMethod) {
		paymentError(c, common.NewMessage("Payment method does not exist"))
		return
	}

	callBackAddress := service.GetCallbackAddress()
	returnUrl, _ := url.Parse(paymentReturnPath(epayResultPath))
	notifyUrl, _ := url.Parse(callBackAddress + "/api/user/epay/notify")
	tradeNo := fmt.Sprintf("%s%d", common.GetRandomString(6), time.Now().Unix())
	tradeNo = fmt.Sprintf("USR%dNO%s", id, tradeNo)
	orderAmount := amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dAmount := decimal.NewFromInt(orderAmount)
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		orderAmount = dAmount.Div(dQuotaPerUnit).IntPart()
	}
	// RechargeEpay credits orderAmount * QuotaPerUnit, so the bonus is derived
	// from that same paid quota.
	paidQuota, err := validateCreditedQuota(decimal.NewFromInt(orderAmount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": err.Error()})
		return
	}
	bonusQuota, ok := resolveTopUpBonusQuota(c, id, amount, paidQuota)
	if !ok {
		return
	}
	client := GetEpayClient()
	if client == nil {
		paymentError(c, common.NewMessage("Payment information has not been configured by administrator"))
		return
	}

	qrGuard := operation_setting.GetEpayQRGuard()
	// With the guard on, Alipay takes the same QR popup path as WeChat; the
	// gateway link is only reachable through our /pay/g/<token> entry.
	useQRGuard := restricted && qrGuard.Enabled
	if useQRGuard || req.PaymentMethod == "wxpay" {
		// Create the local order before contacting mapi.php so an accepted
		// gateway order always has a pending record available to the callback.
		topUp := &model.TopUp{
			UserId:          id,
			Amount:          orderAmount,
			Money:           payMoney,
			TradeNo:         tradeNo,
			PaymentMethod:   req.PaymentMethod,
			PaymentProvider: model.PaymentProviderEpay,
			CreateTime:      time.Now().Unix(),
			Status:          common.TopUpStatusPending,
			BonusQuota:      bonusQuota,
			Fee:             fee,
		}
		if err := model.CreatePendingEpayQRTopUp(topUp); err != nil {
			var limitMessage *common.Message
			if errors.As(err, &limitMessage) && limitMessage.Key == model.EpayOrderLimitMessageKey {
				paymentError(c, limitMessage)
				return
			}
			if errors.Is(err, model.ErrPendingEpayQROrder) {
				common.ApiErrorMsg(c, err.Error())
				return
			}
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 创建微信充值订单失败 user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "创建订单失败"})
			return
		}

		qrCode, err := requestEpayQRCode(
			c.Request.Context(),
			req.PaymentMethod,
			tradeNo,
			fmt.Sprintf("TUC%d", amount),
			strconv.FormatFloat(payMoney, 'f', 2, 64),
			notifyUrl.String(),
			returnUrl.String(),
			c.ClientIP(),
		)
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 微信二维码创建失败 user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
			var rejectedErr *epayQRCodeRejectedError
			if errors.As(err, &rejectedErr) {
				_ = model.UpdatePendingTopUpStatus(tradeNo, model.PaymentProviderEpay, common.TopUpStatusExpired)
				c.JSON(http.StatusOK, gin.H{"message": "error", "data": "拉起支付失败"})
				return
			}

			// Keep the pending order so a later status poll can recover a payment
			// accepted by the gateway. The client receives the trade number so it
			// can cancel this order instead of becoming blocked by it.
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "二维码创建失败，请取消当前订单后重试",
				"data": gin.H{
					"trade_no":   tradeNo,
					"expires_at": model.EpayOrderExpiresAt(topUp.CreateTime),
				},
			})
			return
		}
		if err := model.UpdateEpayQRCode(tradeNo, qrCode); err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 微信二维码保存失败 user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "二维码保存失败，请取消当前订单后重试",
				"data": gin.H{
					"trade_no":   tradeNo,
					"expires_at": model.EpayOrderExpiresAt(topUp.CreateTime),
				},
			})
			return
		}
		if time.Now().Unix() >= model.EpayOrderExpiresAt(topUp.CreateTime) {
			_ = model.ExpirePendingEpayQRTopUp(id, tradeNo)
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "订单已过期，请重新创建"})
			return
		}

		data := gin.H{
			"qrcode":     qrCode,
			"trade_no":   tradeNo,
			"expires_at": model.EpayOrderExpiresAt(topUp.CreateTime),
		}
		if useQRGuard {
			token, tokenErr := model.CreateEpayQRToken(tradeNo, id, req.PaymentMethod, qrGuard.TTLSeconds)
			if tokenErr != nil {
				logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 二维码令牌创建失败 user_id=%d trade_no=%s error=%q", id, tradeNo, tokenErr.Error()))
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": "二维码创建失败，请取消当前订单后重试",
					"data": gin.H{
						"trade_no":   tradeNo,
						"expires_at": model.EpayOrderExpiresAt(topUp.CreateTime),
					},
				})
				return
			}
			data = epayQRCodePayload(topUp, token, 1, qrGuard)
		}
		logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 二维码订单创建成功 user_id=%d trade_no=%s method=%s amount=%d money=%.2f fee=%.2f", id, tradeNo, req.PaymentMethod, amount, payMoney, fee))
		c.JSON(http.StatusOK, gin.H{
			"message": "success",
			"data":    data,
		})
		return
	}
	uri, params, err := client.Purchase(&epay.PurchaseArgs{
		Type:           req.PaymentMethod,
		ServiceTradeNo: tradeNo,
		Name:           fmt.Sprintf("TUC%d", amount),
		Money:          strconv.FormatFloat(payMoney, 'f', 2, 64),
		Device:         epay.PC,
		NotifyUrl:      notifyUrl,
		ReturnUrl:      returnUrl,
	})
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay failed to start payment user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          orderAmount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   req.PaymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
		BonusQuota:      bonusQuota,
		Fee:             fee,
	}
	if restricted {
		err = model.CreateEpayTopUpWithinOrderLimit(topUp)
	} else {
		err = topUp.Insert()
	}
	if err != nil {
		var limitMessage *common.Message
		if errors.As(err, &limitMessage) && limitMessage.Key == model.EpayOrderLimitMessageKey {
			paymentError(c, limitMessage)
			return
		}
		logger.LogError(c.Request.Context(), common.LogText("Epay failed to create top-up order user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay top-up order created user_id=%d trade_no=%s payment_method=%s amount=%d money=%.2f fee=%.2f uri=%q params=%q", id, tradeNo, req.PaymentMethod, amount, payMoney, fee, uri, common.GetJsonString(params)))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri})
}

// tradeNo lock
var orderLocks sync.Map
var createLock sync.Mutex

// refCountedMutex 带引用计数的互斥锁，确保最后一个使用者才从 map 中删除
type refCountedMutex struct {
	mu       sync.Mutex
	refCount int
}

// LockOrder 尝试对给定订单号加锁
func LockOrder(tradeNo string) {
	createLock.Lock()
	var rcm *refCountedMutex
	if v, ok := orderLocks.Load(tradeNo); ok {
		rcm = v.(*refCountedMutex)
	} else {
		rcm = &refCountedMutex{}
		orderLocks.Store(tradeNo, rcm)
	}
	rcm.refCount++
	createLock.Unlock()
	rcm.mu.Lock()
}

// UnlockOrder 释放给定订单号的锁
func UnlockOrder(tradeNo string) {
	v, ok := orderLocks.Load(tradeNo)
	if !ok {
		return
	}
	rcm := v.(*refCountedMutex)
	rcm.mu.Unlock()

	createLock.Lock()
	rcm.refCount--
	if rcm.refCount == 0 {
		orderLocks.Delete(tradeNo)
	}
	createLock.Unlock()
}

func EpayNotify(c *gin.Context) {
	if !isEpayWebhookEnabled() {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	var params map[string]string

	if c.Request.Method == "POST" {
		// POST 请求：从 POST body 解析参数
		if err := c.Request.ParseForm(); err != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to parse POST form path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
			_, _ = c.Writer.Write([]byte("fail"))
			return
		}
		params = lo.Reduce(lo.Keys(c.Request.PostForm), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.PostForm.Get(t)
			return r
		}, map[string]string{})
	} else {
		// GET 请求：从 URL Query 解析参数
		params = lo.Reduce(lo.Keys(c.Request.URL.Query()), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.URL.Query().Get(t)
			return r
		}, map[string]string{})
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook received request path=%q client_ip=%s method=%s params=%q", c.Request.RequestURI, c.ClientIP(), c.Request.Method, common.GetJsonString(params)))

	if len(params) == 0 {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook params are empty path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	client := GetEpayClient()
	if client == nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay client is not initialized path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		}
		return
	}
	verifyInfo, err := client.Verify(params)
	if err != nil || !verifyInfo.VerifyStatus {
		if _, writeErr := c.Writer.Write([]byte("fail")); writeErr != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), writeErr.Error()))
		}
		if err != nil {
			logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook signature verification failed path=%q client_ip=%s verify_error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		} else {
			logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook signature verification failed path=%q client_ip=%s verify_status=false", c.Request.RequestURI, c.ClientIP()))
		}
		return
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook signature verified trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))

	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		// 进程内锁只是优化；重复/并发回调的正确性由 RechargeEpay 的
		// 数据库行锁 + 事务内状态校验保证（多实例部署下同样安全）。
		LockOrder(verifyInfo.ServiceTradeNo)
		defer UnlockOrder(verifyInfo.ServiceTradeNo)
		localOrder := model.GetTopUpByTradeNo(verifyInfo.ServiceTradeNo)
		if localOrder == nil || localOrder.PaymentProvider != model.PaymentProviderEpay {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 回调订单不存在 trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
			_, _ = c.Writer.Write([]byte("fail"))
			return
		}
		var gatewayBuyer string
		if localOrder.Status != common.TopUpStatusSuccess {
			verifiedOrder, err := confirmEpayGatewayPayment(c.Request.Context(), verifyInfo.ServiceTradeNo, verifyInfo.TradeNo, localOrder.Money)
			if err != nil {
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 回调二次查单未通过，拒绝入账 trade_no=%s gateway_trade_no=%s callback_money=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, verifyInfo.TradeNo, verifyInfo.Money, c.ClientIP(), err.Error()))
				_, _ = c.Writer.Write([]byte("fail"))
				return
			}
			gatewayBuyer = verifiedOrder.Buyer
		}
		alreadyDone, err := model.RechargeEpay(verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP(), gatewayBuyer)
		if err != nil {
			switch {
			case errors.Is(err, model.ErrTopUpNotFound):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay callback order not found trade_no=%s callback_type=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP(), common.GetJsonString(verifyInfo)))
			case errors.Is(err, model.ErrPaymentMethodMismatch):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay order payment gateway mismatch trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
			case errors.Is(err, model.ErrTopUpStatusInvalid):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay order status invalid trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
			default:
				logger.LogError(c.Request.Context(), common.LogText("Epay top-up processing failed trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), err.Error()))
			}
			if _, writeErr := c.Writer.Write([]byte("fail")); writeErr != nil {
				logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), writeErr.Error()))
			}
			return
		}
		if alreadyDone {
			logger.LogInfo(c.Request.Context(), common.LogText("Epay duplicate callback ignored trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
		} else {
			logger.LogInfo(c.Request.Context(), common.LogText("Epay top-up succeeded trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
		}
	} else {
		logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook ignored event trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))
	}
	if _, writeErr := c.Writer.Write([]byte("success")); writeErr != nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), writeErr.Error()))
	}
}

func RequestAmount(c *gin.Context) {
	var req AmountRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}

	if req.Amount < getMinTopup() {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": getMinTopup()}))
		return
	}
	id := c.GetInt("id")
	if rejectInvalidTopUpQuota(c, id, req.Amount) {
		return
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	payMoney, fee := getPayMoney(req.Amount, group)
	if payMoney <= 0.01 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data":    strconv.FormatFloat(payMoney, 'f', 2, 64),
		"fee":     strconv.FormatFloat(fee, 'f', 2, 64),
	})
}

func GetUserTopUps(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	var (
		topups []*model.TopUp
		total  int64
		err    error
	)
	if keyword != "" {
		topups, total, err = model.SearchUserTopUps(userId, keyword, pageInfo)
	} else {
		topups, total, err = model.GetUserTopUps(userId, pageInfo)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

// GetUserTopUpStatus returns the status of one of the authenticated user's
// orders so the in-page QR payment dialog can stop polling after the callback.
func GetUserTopUpStatus(c *gin.Context) {
	tradeNo := strings.TrimSpace(c.Query("trade_no"))
	if tradeNo == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "error", "data": "未提供支付单号"})
		return
	}

	topUp := model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil || topUp.UserId != c.GetInt("id") || topUp.PaymentProvider != model.PaymentProviderEpay {
		c.JSON(http.StatusNotFound, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}

	qrMethod := operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod)
	if topUp.Status == common.TopUpStatusPending && qrMethod {
		if model.EpayOrderExpiresAt(topUp.CreateTime) <= time.Now().Unix() {
			if err := model.ExpirePendingEpayQRTopUp(topUp.UserId, tradeNo); err != nil {
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付二维码订单过期失败 trade_no=%s error=%q", tradeNo, err.Error()))
			}
			topUp = model.GetTopUpByTradeNo(tradeNo)
		}
	}
	if (topUp.Status == common.TopUpStatusPending || topUp.Status == common.TopUpStatusCancelled || topUp.Status == common.TopUpStatusExpired) && qrMethod {
		verifiedOrder, queryErr := confirmEpayGatewayPayment(c.Request.Context(), tradeNo, "", topUp.Money)
		if queryErr != nil && !errors.Is(queryErr, errEpayGatewayOrderUnpaid) {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付主动查单失败 trade_no=%s user_id=%d error=%q", tradeNo, topUp.UserId, queryErr.Error()))
		} else if queryErr == nil {
			if _, rechargeErr := model.RechargeEpay(tradeNo, topUp.PaymentMethod, c.ClientIP(), verifiedOrder.Buyer); rechargeErr != nil {
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付主动查单确认支付但入账失败 trade_no=%s user_id=%d error=%q", tradeNo, topUp.UserId, rechargeErr.Error()))
			}
			topUp = model.GetTopUpByTradeNo(tradeNo)
		}
	}

	payload := gin.H{
		"trade_no":      topUp.TradeNo,
		"status":        topUp.Status,
		"complete_time": topUp.CompleteTime,
		"expires_at":    model.EpayOrderExpiresAt(topUp.CreateTime),
	}
	if epayQRGuardApplies(topUp) {
		guard := operation_setting.GetEpayQRGuard()
		count, countErr := model.CountEpayQRTokenRefreshes(topUp.TradeNo)
		if countErr != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 统计二维码刷新次数失败 trade_no=%s error=%q", topUp.TradeNo, countErr.Error()))
		}
		token := currentEpayQRToken(topUp)
		maps.Copy(payload, epayQRCodePayload(topUp, token, count, guard))
		if token == nil {
			payload["qrcode_needs_refresh"] = true
			payload["qrcode_refresh_limit_reached"] = guard.RefreshLimitReached(count)
		}
	}
	common.ApiSuccess(c, payload)
}

// GetPendingWechatTopUp restores an active QR payment when the user reopens
// the wallet page. The QR payload is persisted with the local order so a page
// refresh does not create a second gateway order.
func GetPendingWechatTopUp(c *gin.Context) {
	topUp, err := model.GetPendingEpayQRTopUp(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if topUp == nil {
		common.ApiSuccess(c, nil)
		return
	}
	if strings.TrimSpace(topUp.QRCode) == "" {
		callbackAddress := service.GetCallbackAddress()
		returnURL, _ := url.Parse(paymentReturnPath(epayResultPath))
		notifyURL, _ := url.Parse(callbackAddress + "/api/user/epay/notify")
		qrCode, qrErr := requestEpayQRCode(
			c.Request.Context(),
			topUp.PaymentMethod,
			topUp.TradeNo,
			"TUC",
			strconv.FormatFloat(topUp.Money, 'f', 2, 64),
			notifyURL.String(),
			returnURL.String(),
			c.ClientIP(),
		)
		if qrErr == nil {
			topUp.QRCode = qrCode
			if saveErr := model.UpdateEpayQRCode(topUp.TradeNo, qrCode); saveErr != nil {
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付恢复微信二维码保存失败 trade_no=%s error=%q", topUp.TradeNo, saveErr.Error()))
			}
		}
	}
	payload := gin.H{
		"qrcode":     topUp.QRCode,
		"trade_no":   topUp.TradeNo,
		"expires_at": model.EpayOrderExpiresAt(topUp.CreateTime),
	}
	if epayQRGuardApplies(topUp) {
		guard := operation_setting.GetEpayQRGuard()
		count, countErr := model.CountEpayQRTokenRefreshes(topUp.TradeNo)
		if countErr != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 统计二维码刷新次数失败 trade_no=%s error=%q", topUp.TradeNo, countErr.Error()))
		}
		token := currentEpayQRToken(topUp)
		maps.Copy(payload, epayQRCodePayload(topUp, token, count, guard))
		if token == nil {
			payload["qrcode_needs_refresh"] = true
			payload["qrcode_refresh_limit_reached"] = guard.RefreshLimitReached(count)
		}
	}
	common.ApiSuccess(c, payload)
}

// CancelUserTopUp expires the authenticated user's pending WeChat Epay order.
func CancelUserTopUp(c *gin.Context) {
	var req CancelTopUpRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TradeNo) == "" {
		common.ApiErrorMsg(c, "未提供支付单号")
		return
	}

	tradeNo := strings.TrimSpace(req.TradeNo)
	if err := model.CancelPendingEpayQRTopUp(c.GetInt("id"), tradeNo); err != nil {
		common.ApiError(c, err)
		return
	}

	common.ApiSuccess(c, gin.H{
		"trade_no": tradeNo,
		"status":   common.TopUpStatusCancelled,
	})
}

// topUpUserIdFromQuery reads the optional user_id filter of the admin top-up
// order list and export. It answers the request and returns false when the
// value is not one positive ID.
func topUpUserIdFromQuery(c *gin.Context) (int, bool) {
	userIdQuery, exists := c.Request.URL.Query()["user_id"]
	if !exists {
		return 0, true
	}
	if len(userIdQuery) == 1 {
		if userId, err := strconv.Atoi(userIdQuery[0]); err == nil && userId > 0 {
			return userId, true
		}
	}
	c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid user ID"})
	return 0, false
}

// GetAllTopUps 管理员获取全平台充值记录
func GetAllTopUps(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId, ok := topUpUserIdFromQuery(c)
	if !ok {
		return
	}
	filter := model.TopUpFilter{
		Keyword:       c.Query("keyword"),
		UserId:        userId,
		PaymentMethod: strings.TrimSpace(c.Query("payment_method")),
		TxHash:        strings.TrimSpace(c.Query("tx_hash")),
	}

	var (
		topups []*model.AdminTopUp
		total  int64
		err    error
	)
	if filter.Keyword != "" || filter.UserId > 0 || filter.PaymentMethod != "" || filter.TxHash != "" {
		topups, total, err = model.SearchAllTopUps(filter, pageInfo)
	} else {
		topups, total, err = model.GetAllTopUps(pageInfo)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

// ExportAllTopUps streams the top-up orders matching the order number, user,
// payment method and creation time search as one JSON order per line, newest
// first, and ends with an API response object: success with the order count,
// or the failure.
func ExportAllTopUps(c *gin.Context) {
	userId, ok := topUpUserIdFromQuery(c)
	if !ok {
		return
	}
	filter := model.TopUpFilter{
		Keyword:       strings.TrimSpace(c.Query("keyword")),
		UserId:        userId,
		PaymentMethod: strings.TrimSpace(c.Query("payment_method")),
		TxHash:        strings.TrimSpace(c.Query("tx_hash")),
	}
	filter.StartTimestamp, _ = strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	filter.EndTimestamp, _ = strconv.ParseInt(c.Query("end_timestamp"), 10, 64)

	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	count := 0
	ctx := c.Request.Context()
	err := model.StreamAllTopUps(ctx, filter, func(topUp *model.AdminTopUp) error {
		line, err := common.Marshal(topUp)
		if err != nil {
			return err
		}
		if _, err := c.Writer.Write(append(line, '\n')); err != nil {
			return err
		}
		count++
		return nil
	})
	if ctx.Err() != nil {
		return
	}
	// The status is already sent, so the result object becomes the last line.
	if err != nil {
		var message *common.Message
		if errors.As(err, &message) {
			common.ApiError(c, err)
			return
		}
		common.SysError(common.LogText("failed to export topups: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export recharge orders")
		return
	}
	common.ApiSuccess(c, gin.H{"count": count})
}

type AdminCompleteTopupRequest struct {
	TradeNo string `json:"trade_no"`
}

// AdminCompleteTopUp 管理员补单接口
func AdminCompleteTopUp(c *gin.Context) {
	var req AdminCompleteTopupRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	// 订单级互斥，防止并发补单
	LockOrder(req.TradeNo)
	defer UnlockOrder(req.TradeNo)

	if err := model.ManualCompleteTopUp(req.TradeNo, c.ClientIP(), model.QuotaCreditMeta{
		OperatorId: c.GetInt("id"), Ip: c.ClientIP(), RequestId: c.GetString(common.RequestIdKey),
	}); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

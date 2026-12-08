package operation_setting

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/shopspring/decimal"
)

// MaxTopUpBonusPercent bounds an administrator bonus tier so a mistyped value
// cannot multiply credited quota without limit.
const MaxTopUpBonusPercent = 1000

type PaymentSetting struct {
	AmountOptions  []int           `json:"amount_options"`
	AmountDiscount map[int]float64 `json:"amount_discount"` // 充值金额对应的折扣，例如 100 元 0.9 表示 100 元充值享受 9 折优惠
	// AmountBonus 充值赠送阶梯：键为最低充值数量，值为赠送百分比。
	// 例如 {"100":10,"500":20} 表示充值满 100 送 10%，满 500 送 20%，取满足条件的最高一档。
	AmountBonus map[int]float64 `json:"amount_bonus"`

	// 易支付手续费门槛：开启后，原应付金额（元）低于 EpayFeeThreshold 的订单
	// 按 EpayFeeRate（百分比）向用户加收手续费；达到门槛的订单由商户承担。
	EpayFeeEnabled   bool    `json:"epay_fee_enabled"`
	EpayFeeThreshold float64 `json:"epay_fee_threshold"`
	EpayFeeRate      float64 `json:"epay_fee_rate"`

	// 易支付微信/支付宝充值金额必须为最低充值额（MinTopUp）的整数倍。
	EpayMultipleMinTopUpEnabled bool `json:"epay_multiple_min_topup_enabled"`

	// 易支付微信/支付宝下单频率限制：窗口内未付款订单数达到上限后拒绝新建订单。
	EpayOrderLimitEnabled       bool `json:"epay_order_limit_enabled"`
	EpayOrderLimitWindowMinutes int  `json:"epay_order_limit_window_minutes"`
	EpayOrderLimitMaxUnpaid     int  `json:"epay_order_limit_max_unpaid"`

	// 易支付二维码过期保护：二维码里放本站跳转链接，令牌到期后旧码自动作废。
	EpayQRGuardEnabled   bool `json:"epay_qr_guard_enabled"`
	EpayQRTTLSeconds     int  `json:"epay_qr_ttl_seconds"`
	EpayQRAutoRefresh    bool `json:"epay_qr_auto_refresh"`
	EpayQRConfirmEnabled bool `json:"epay_qr_confirm_enabled"`
	EpayQRMaxRefresh     int  `json:"epay_qr_max_refresh"`

	// 易支付多付款人封号：同一账户在窗口内被过多不同付款账号付款时暂停账户。
	EpayPayerBanEnabled    bool     `json:"epay_payer_ban_enabled"`
	EpayPayerBanMaxPayers  int      `json:"epay_payer_ban_max_payers"`
	EpayPayerBanWindowDays int      `json:"epay_payer_ban_window_days"`
	EpayPayerBanMessage    string   `json:"epay_payer_ban_message"`
	EpayPayerBanChannels   []string `json:"epay_payer_ban_channels"`

	ComplianceConfirmed    bool   `json:"compliance_confirmed"`
	ComplianceTermsVersion string `json:"compliance_terms_version"`
	ComplianceConfirmedAt  int64  `json:"compliance_confirmed_at"`
	ComplianceConfirmedBy  int    `json:"compliance_confirmed_by"`
	ComplianceConfirmedIP  string `json:"compliance_confirmed_ip"`

	// 易支付签名方式：MD5 使用 EpayKey；RSA 使用商户私钥签名请求、平台公钥验证回调。
	EpaySignType           string `json:"epay_sign_type"`
	EpayMerchantPrivateKey string `json:"epay_merchant_private_key"`
	EpayPlatformPublicKey  string `json:"epay_platform_public_key"`
}

const CurrentComplianceTermsVersion = "v1"

const (
	EpaySignTypeMD5 = "MD5"
	EpaySignTypeRSA = "RSA"

	EpaySignTypeOptionKey           = "payment_setting.epay_sign_type"
	EpayMerchantPrivateKeyOptionKey = "payment_setting.epay_merchant_private_key"
	EpayPlatformPublicKeyOptionKey  = "payment_setting.epay_platform_public_key"
)

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions:  []int{10, 20, 50, 100, 200, 500},
	AmountDiscount: map[int]float64{},
	AmountBonus:    map[int]float64{},
	// 没有保存过签名方式的站点按 MD5 运行，升级后行为不变。
	EpaySignType: EpaySignTypeMD5,
	// 两项限制默认开启；已有站点升级后库里没有这些键，保持此处默认值。
	EpayMultipleMinTopUpEnabled: true,
	EpayOrderLimitEnabled:       true,
	EpayOrderLimitWindowMinutes: DefaultEpayOrderLimitWindowMinutes,
	EpayOrderLimitMaxUnpaid:     DefaultEpayOrderLimitMaxUnpaid,
	// 二维码过期保护默认关闭，升级后站点行为不变；管理员在支付异常管理里开启。
	EpayQRTTLSeconds:     DefaultEpayQRTTLSeconds,
	EpayQRAutoRefresh:    true,
	EpayQRConfirmEnabled: true,
	EpayQRMaxRefresh:     DefaultEpayQRMaxRefresh,
	// 多付款人封号默认关闭，阈值 3 表示第 4 个不同付款人出现时触发。
	EpayPayerBanMaxPayers:  DefaultEpayPayerBanMaxPayers,
	EpayPayerBanWindowDays: DefaultEpayPayerBanWindowDays,
	EpayPayerBanChannels:   []string{"wxpay", "alipay"},
}

const (
	DefaultEpayQRTTLSeconds       = 60
	MinEpayQRTTLSeconds           = 10
	MaxEpayQRTTLSeconds           = 600
	DefaultEpayQRMaxRefresh       = 20
	MaxEpayQRMaxRefresh           = 100
	DefaultEpayPayerBanMaxPayers  = 3
	MaxEpayPayerBanMaxPayers      = 50
	DefaultEpayPayerBanWindowDays = 30
	MaxEpayPayerBanWindowDays     = 365
)

const (
	DefaultEpayOrderLimitWindowMinutes = 60
	DefaultEpayOrderLimitMaxUnpaid     = 3
	MaxEpayOrderLimitWindowMinutes     = 1440
	MaxEpayOrderLimitMaxUnpaid         = 100
)

// RestrictedEpayPaymentMethods are the only Epay payment methods the
// amount-multiple rule and the order-frequency limit apply to. Site-defined
// Epay methods (custom1 and the like) are never in this list.
var RestrictedEpayPaymentMethods = []string{"wxpay", "alipay"}

// IsRestrictedEpayPaymentMethod reports whether method is exactly one of
// RestrictedEpayPaymentMethods.
func IsRestrictedEpayPaymentMethod(method string) bool {
	return slices.Contains(RestrictedEpayPaymentMethods, method)
}

// EpayOrderLimit is the order-frequency limit in effect. Stored values outside
// the allowed range fall back to the defaults so a corrupted value can neither
// disable the limit nor block every order.
type EpayOrderLimit struct {
	Enabled       bool
	WindowSeconds int64
	MaxUnpaid     int
}

func GetEpayOrderLimit() EpayOrderLimit {
	window := paymentSetting.EpayOrderLimitWindowMinutes
	if window < 1 || window > MaxEpayOrderLimitWindowMinutes {
		window = DefaultEpayOrderLimitWindowMinutes
	}
	maxUnpaid := paymentSetting.EpayOrderLimitMaxUnpaid
	if maxUnpaid < 1 || maxUnpaid > MaxEpayOrderLimitMaxUnpaid {
		maxUnpaid = DefaultEpayOrderLimitMaxUnpaid
	}
	return EpayOrderLimit{
		Enabled:       paymentSetting.EpayOrderLimitEnabled,
		WindowSeconds: int64(window) * 60,
		MaxUnpaid:     maxUnpaid,
	}
}

// ValidateEpayOrderLimitOption rejects window and threshold values outside
// their allowed ranges before they are saved.
func ValidateEpayOrderLimitOption(key, raw string) error {
	var minValue, maxValue int
	var message string
	switch key {
	case "payment_setting.epay_order_limit_window_minutes":
		minValue, maxValue = 1, MaxEpayOrderLimitWindowMinutes
		message = "The window must be between 1 and 1440 minutes"
	case "payment_setting.epay_order_limit_max_unpaid":
		minValue, maxValue = 1, MaxEpayOrderLimitMaxUnpaid
		message = "The maximum number of unpaid orders must be between 1 and 100"
	default:
		return nil
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < minValue || value > maxValue {
		return common.NewMessage(message)
	}
	return nil
}

// EpayQRGuard is the QR expiry protection in effect. Stored values outside the
// allowed ranges fall back to the defaults so a corrupted option cannot make a
// QR code live longer than intended.
type EpayQRGuard struct {
	Enabled        bool
	TTLSeconds     int
	AutoRefresh    bool
	ConfirmEnabled bool
	MaxRefresh     int
}

func GetEpayQRGuard() EpayQRGuard {
	ttl := paymentSetting.EpayQRTTLSeconds
	if ttl < MinEpayQRTTLSeconds || ttl > MaxEpayQRTTLSeconds {
		ttl = DefaultEpayQRTTLSeconds
	}
	maxRefresh := paymentSetting.EpayQRMaxRefresh
	if maxRefresh < 1 || maxRefresh > MaxEpayQRMaxRefresh {
		maxRefresh = DefaultEpayQRMaxRefresh
	}
	return EpayQRGuard{
		Enabled:        paymentSetting.EpayQRGuardEnabled,
		TTLSeconds:     ttl,
		AutoRefresh:    paymentSetting.EpayQRAutoRefresh,
		ConfirmEnabled: paymentSetting.EpayQRConfirmEnabled,
		MaxRefresh:     maxRefresh,
	}
}

// RefreshLimitReached reports whether an order that has issued issuedCount
// codes may not be refreshed again. The first code is not a refresh, so an
// order may issue MaxRefresh+1 codes in total.
func (g EpayQRGuard) RefreshLimitReached(issuedCount int64) bool {
	return issuedCount > int64(g.MaxRefresh)
}

// ValidateEpayQRGuardOption rejects TTL and refresh counts outside their allowed
// ranges before they are saved.
func ValidateEpayQRGuardOption(key, raw string) error {
	var minValue, maxValue int
	var message string
	switch key {
	case "payment_setting.epay_qr_ttl_seconds":
		minValue, maxValue = MinEpayQRTTLSeconds, MaxEpayQRTTLSeconds
		message = "The QR refresh interval must be between 10 and 600 seconds"
	case "payment_setting.epay_qr_max_refresh":
		minValue, maxValue = 1, MaxEpayQRMaxRefresh
		message = "The maximum QR refreshes must be between 1 and 100"
	default:
		return nil
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < minValue || value > maxValue {
		return common.NewMessage(message)
	}
	return nil
}

// EpayPayerBan is the multi-payer account suspension rule in effect.
type EpayPayerBan struct {
	Enabled       bool
	MaxPayers     int
	WindowSeconds int64
	Message       string
	Channels      []string
}

func GetEpayPayerBan() EpayPayerBan {
	maxPayers := paymentSetting.EpayPayerBanMaxPayers
	if maxPayers < 1 || maxPayers > MaxEpayPayerBanMaxPayers {
		maxPayers = DefaultEpayPayerBanMaxPayers
	}
	windowDays := paymentSetting.EpayPayerBanWindowDays
	if windowDays < 0 || windowDays > MaxEpayPayerBanWindowDays {
		windowDays = DefaultEpayPayerBanWindowDays
	}
	channels := paymentSetting.EpayPayerBanChannels
	if len(channels) == 0 {
		channels = RestrictedEpayPaymentMethods
	}
	return EpayPayerBan{
		Enabled:       paymentSetting.EpayPayerBanEnabled,
		MaxPayers:     maxPayers,
		WindowSeconds: int64(windowDays) * 24 * 60 * 60,
		Message:       strings.TrimSpace(paymentSetting.EpayPayerBanMessage),
		Channels:      channels,
	}
}

// AppliesToPaymentMethod reports whether the ban rule counts this method.
func (ban EpayPayerBan) AppliesToPaymentMethod(method string) bool {
	return slices.Contains(ban.Channels, method)
}

// MaxEpayPayerBanMessageLength bounds the administrator text shown at login.
const MaxEpayPayerBanMessageLength = 200

// ValidateEpayPayerBanOption rejects a payer threshold or window outside its
// allowed range, and an overly long login message.
func ValidateEpayPayerBanOption(key, raw string) error {
	switch key {
	case "payment_setting.epay_payer_ban_max_payers":
		value, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || value < 1 || value > MaxEpayPayerBanMaxPayers {
			return common.NewMessage("The payer limit must be between 1 and 50")
		}
	case "payment_setting.epay_payer_ban_window_days":
		value, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || value < 0 || value > MaxEpayPayerBanWindowDays {
			return common.NewMessage("The window must be between 0 and 365 days")
		}
	case "payment_setting.epay_payer_ban_message":
		if len([]rune(raw)) > MaxEpayPayerBanMessageLength {
			return common.NewMessage("The message cannot exceed {{max}} characters", map[string]any{"max": MaxEpayPayerBanMessageLength})
		}
	case "payment_setting.epay_payer_ban_channels":
		return ValidateEpayPayerBanChannelsJSON(raw)
	}
	return nil
}

// ValidateEpayPayerBanChannelsJSON requires a JSON array of Epay methods.
func ValidateEpayPayerBanChannelsJSON(raw string) error {
	var channels []string
	if err := common.UnmarshalJsonStr(raw, &channels); err != nil {
		return common.NewMessage("The payer ban channels must be a JSON array")
	}
	for _, channel := range channels {
		if !IsRestrictedEpayPaymentMethod(channel) {
			return common.NewMessage("Only WeChat Pay and Alipay can be used for the payer limit")
		}
	}
	return nil
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	return &paymentSetting
}

func IsPaymentComplianceConfirmed() bool {
	return paymentSetting.ComplianceConfirmed &&
		paymentSetting.ComplianceTermsVersion == CurrentComplianceTermsVersion
}

// TopUpBonusPercent returns the bonus percentage of the highest tier whose
// threshold the amount reaches, or 0 when no tier applies. Tiers that fail
// validation are ignored so a corrupted stored value never inflates credit.
func TopUpBonusPercent(amount int64) float64 {
	bestThreshold := int64(-1)
	bestPercent := 0.0
	for threshold, percent := range paymentSetting.AmountBonus {
		if !isValidTopUpBonusTier(threshold, percent) || amount < int64(threshold) {
			continue
		}
		if int64(threshold) > bestThreshold {
			bestThreshold = int64(threshold)
			bestPercent = percent
		}
	}
	return bestPercent
}

func isValidTopUpBonusTier(threshold int, percent float64) bool {
	return threshold > 0 &&
		!math.IsNaN(percent) && !math.IsInf(percent, 0) &&
		percent > 0 && percent <= MaxTopUpBonusPercent
}

// ValidateAmountBonusJSON rejects tier maps that cannot be applied safely.
func ValidateAmountBonusJSON(raw string) error {
	tiers := map[int]float64{}
	if err := common.UnmarshalJsonStr(raw, &tiers); err != nil {
		return fmt.Errorf("充值赠送配置必须是 {\"最低充值数量\": 赠送百分比} 格式的 JSON 对象")
	}
	for threshold, percent := range tiers {
		if !isValidTopUpBonusTier(threshold, percent) {
			return fmt.Errorf("充值赠送档位无效：最低充值数量必须大于 0，赠送百分比必须大于 0 且不超过 %d", MaxTopUpBonusPercent)
		}
	}
	return nil
}

// ValidateEpaySignOption checks a change to the Epay signing settings against
// the saved ones. While RSA is active, both keys must parse; under MD5 only a
// newly entered key is checked.
func ValidateEpaySignOption(key, value string) error {
	if key != EpaySignTypeOptionKey && key != EpayMerchantPrivateKeyOptionKey && key != EpayPlatformPublicKeyOptionKey {
		return nil
	}
	// Saved values are written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	signType := paymentSetting.EpaySignType
	privateKey := paymentSetting.EpayMerchantPrivateKey
	publicKey := paymentSetting.EpayPlatformPublicKey
	common.OptionMapRWMutex.RUnlock()
	switch key {
	case EpaySignTypeOptionKey:
		if value != EpaySignTypeMD5 && value != EpaySignTypeRSA {
			return common.NewMessage("Epay signature type must be MD5 or RSA")
		}
		signType = value
	case EpayMerchantPrivateKeyOptionKey:
		privateKey = value
	case EpayPlatformPublicKeyOptionKey:
		publicKey = value
	}
	rsaActive := signType == EpaySignTypeRSA
	if rsaActive || (key == EpayMerchantPrivateKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPrivateKey(privateKey); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
	}
	if rsaActive || (key == EpayPlatformPublicKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPublicKey(publicKey); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
	}
	return nil
}

// MaxEpayFeeRate bounds the Epay surcharge percentage so a mistyped value
// (60 instead of 0.6) cannot overcharge users.
const MaxEpayFeeRate = 20

// EpayTopUpFee returns the surcharge the user pays on an Epay order whose
// amount before the fee is payMoney yuan: payMoney × rate%, rounded up to the
// cent, when the fee threshold is on and payMoney is below the threshold.
// Orders at or above the threshold return zero because the merchant bears the
// gateway fee. Stored values that fail validation disable the surcharge.
func EpayTopUpFee(payMoney decimal.Decimal) decimal.Decimal {
	rate := paymentSetting.EpayFeeRate
	threshold := paymentSetting.EpayFeeThreshold
	if !paymentSetting.EpayFeeEnabled || payMoney.Sign() <= 0 {
		return decimal.Zero
	}
	if !isValidEpayFeeRate(rate) || rate == 0 || !isValidEpayFeeThreshold(threshold) {
		return decimal.Zero
	}
	if !payMoney.LessThan(decimal.NewFromFloat(threshold)) {
		return decimal.Zero
	}
	return payMoney.Mul(decimal.NewFromFloat(rate)).Div(decimal.NewFromInt(100)).RoundCeil(2)
}

func isValidEpayFeeRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 && rate <= MaxEpayFeeRate
}

func isValidEpayFeeThreshold(threshold float64) bool {
	return !math.IsNaN(threshold) && !math.IsInf(threshold, 0) && threshold >= 0
}

// ValidateEpayFeeRate rejects a surcharge percentage outside 0 to MaxEpayFeeRate.
func ValidateEpayFeeRate(raw string) error {
	rate, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !isValidEpayFeeRate(rate) {
		return fmt.Errorf("手续费费率必须是 0 到 %d 之间的百分比", MaxEpayFeeRate)
	}
	return nil
}

// ValidateEpayFeeThreshold rejects a negative or non-numeric fee threshold.
func ValidateEpayFeeThreshold(raw string) error {
	threshold, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !isValidEpayFeeThreshold(threshold) {
		return errors.New("手续费门槛必须是大于或等于 0 的金额")
	}
	return nil
}

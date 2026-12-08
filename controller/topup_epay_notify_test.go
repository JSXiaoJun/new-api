package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const epayNotifyTestKey = "epay-notify-test-key"

func setupEpayNotifyTest(t *testing.T) {
	t.Helper()
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.TopUpLimitRelease{},
		&model.EpayQRToken{}, &model.EpayPaymentPayer{}, &model.EpayPayerBan{}))
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	confirmPaymentComplianceForTest(t)

	oldAddress, oldID, oldKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	oldMethods, oldQuotaPerUnit := operation_setting.PayMethods, common.QuotaPerUnit
	operation_setting.PayAddress = newFakeEpayGateway(t)
	operation_setting.EpayId = "1000"
	operation_setting.EpayKey = epayNotifyTestKey
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}, {"type": "wxpay"}}
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = oldAddress, oldID, oldKey
		operation_setting.PayMethods, common.QuotaPerUnit = oldMethods, oldQuotaPerUnit
	})
}

// fakeEpayGatewayOrders overrides the act=order answer for a merchant trade
// number. Orders without an override are reported as paid with the local
// order's amount and gateway trade number "GW"+tradeNo, matching
// signedEpayNotifyParams.
var fakeEpayGatewayOrders sync.Map

func setFakeEpayGatewayOrder(t *testing.T, tradeNo string, response map[string]any) {
	t.Helper()
	fakeEpayGatewayOrders.Store(tradeNo, response)
	t.Cleanup(func() { fakeEpayGatewayOrders.Delete(tradeNo) })
}

func newFakeEpayGateway(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		tradeNo := query.Get("out_trade_no")
		var response map[string]any
		switch {
		case r.URL.Path == "/mapi.php":
			// The in-page WeChat QR order: answer with a QR payload.
			response = map[string]any{"code": 1, "qrcode": "weixin://wxpay/test"}
		case r.URL.Path != "/api.php" || query.Get("act") != "order" || query.Get("key") != operation_setting.EpayKey:
			response = map[string]any{"code": -1, "msg": "bad request"}
		default:
			if override, ok := fakeEpayGatewayOrders.Load(tradeNo); ok {
				response = override.(map[string]any)
				break
			}
			money, found := 0.0, false
			if topUp := model.GetTopUpByTradeNo(tradeNo); topUp != nil {
				money, found = topUp.Money, true
			} else if order := model.GetSubscriptionOrderByTradeNo(tradeNo); order != nil {
				money, found = order.Money, true
			}
			if !found {
				response = map[string]any{"code": -1, "msg": "订单号不存在"}
				break
			}
			// Field types follow the gateway documentation: pid, code and status
			// are numbers, money is a two-decimal string.
			pid, err := strconv.Atoi(operation_setting.EpayId)
			require.NoError(t, err)
			response = map[string]any{
				"code": 1, "msg": "查询订单号成功！", "status": 1,
				"pid": pid, "trade_no": "GW" + tradeNo, "out_trade_no": tradeNo,
				"money": strconv.FormatFloat(money, 'f', 2, 64),
			}
		}
		body, err := common.Marshal(response)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func signedEpayNotifyParams(tradeNo, payType, money, key string) url.Values {
	params := epay.GenerateParams(map[string]string{
		"pid":          operation_setting.EpayId,
		"trade_no":     "GW" + tradeNo,
		"out_trade_no": tradeNo,
		"type":         payType,
		"name":         "TUC10",
		"money":        money,
		"trade_status": epay.StatusTradeSuccess,
	}, key)
	values := url.Values{}
	for k, v := range params {
		values.Set(k, v)
	}
	return values
}

func postEpayNotify(t *testing.T, form url.Values) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/epay/notify", strings.NewReader(form.Encode()))
	c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	EpayNotify(c)
	return recorder.Body.String()
}

func userQuotaForEpayNotifyTest(t *testing.T, userID int) int {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("quota").First(&user, userID).Error)
	return user.Quota
}

func TestEpayNotifySimulatedPaymentCreditsWalletOnce(t *testing.T) {
	setupEpayNotifyTest(t)

	user := model.User{Username: "epay_buyer", Password: "password123", Quota: 100, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, Amount: 10, Money: 10, TradeNo: "USR1NOEPAYSIM1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	forged := signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", "wrong-key")
	require.Equal(t, "fail", postEpayNotify(t, forged))
	require.Equal(t, 100, userQuotaForEpayNotifyTest(t, user.Id))

	tampered := signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)
	tampered.Set("money", "1000.00")
	require.Equal(t, "fail", postEpayNotify(t, tampered))
	require.Equal(t, 100, userQuotaForEpayNotifyTest(t, user.Id))

	valid := signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)
	require.Equal(t, "success", postEpayNotify(t, valid))
	require.Equal(t, 100+10*500000, userQuotaForEpayNotifyTest(t, user.Id))

	settled := model.GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, settled)
	require.Equal(t, common.TopUpStatusSuccess, settled.Status)
	require.NotZero(t, settled.CompleteTime)

	var credits int64
	require.NoError(t, model.DB.Model(&model.QuotaCredit{}).
		Where("user_id = ? AND source = ? AND reference = ?", user.Id, "topup", order.TradeNo).
		Count(&credits).Error)
	require.EqualValues(t, 1, credits)

	require.Equal(t, "success", postEpayNotify(t, valid), "gateway retries must be acknowledged")
	require.Equal(t, 100+10*500000, userQuotaForEpayNotifyTest(t, user.Id))
	require.NoError(t, model.DB.Model(&model.QuotaCredit{}).
		Where("user_id = ? AND reference = ?", user.Id, order.TradeNo).Count(&credits).Error)
	require.EqualValues(t, 1, credits)

	unknown := signedEpayNotifyParams("USR1NOEPAYMISSING", "alipay", "10.00", epayNotifyTestKey)
	require.Equal(t, "fail", postEpayNotify(t, unknown))
}

func setTopUpBonusTiersForTest(t *testing.T, tiers map[int]float64) {
	t.Helper()
	paymentSetting := operation_setting.GetPaymentSetting()
	original := paymentSetting.AmountBonus
	paymentSetting.AmountBonus = tiers
	t.Cleanup(func() { paymentSetting.AmountBonus = original })
}

func TestTopUpBonusQuotaPicksHighestReachedTier(t *testing.T) {
	setTopUpBonusTiersForTest(t, map[int]float64{100: 10, 500: 20, 50: 5})

	testCases := []struct {
		name      string
		amount    int64
		paidQuota int
		wantBonus int64
	}{
		{name: "below every tier", amount: 49, paidQuota: 49_000, wantBonus: 0},
		{name: "exactly the lowest tier", amount: 50, paidQuota: 50_000, wantBonus: 2_500},
		{name: "between tiers uses the lower one", amount: 499, paidQuota: 499_000, wantBonus: 49_900},
		{name: "highest tier", amount: 1000, paidQuota: 1_000_000, wantBonus: 200_000},
		{name: "fractional bonus rounds down", amount: 50, paidQuota: 99, wantBonus: 4},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			bonus, err := topUpBonusQuota(tc.amount, tc.paidQuota)
			require.NoError(t, err)
			assert.Equal(t, tc.wantBonus, bonus)
		})
	}
}

func TestTopUpBonusIgnoresInvalidStoredTiers(t *testing.T) {
	setTopUpBonusTiersForTest(t, map[int]float64{0: 50, -10: 50, 100: -5, 200: 5000})
	bonus, err := topUpBonusQuota(1000, 1_000_000)
	require.NoError(t, err)
	assert.Zero(t, bonus)
}

func TestValidateAmountBonusJSON(t *testing.T) {
	testCases := []struct {
		raw     string
		wantErr bool
	}{
		{raw: `{}`},
		{raw: `{"100":10,"500":20.5}`},
		{raw: `{"100":0}`, wantErr: true},
		{raw: `{"100":-5}`, wantErr: true},
		{raw: `{"0":10}`, wantErr: true},
		{raw: `{"100":1001}`, wantErr: true},
		{raw: `[10]`, wantErr: true},
		{raw: `{"abc":10}`, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			err := operation_setting.ValidateAmountBonusJSON(tc.raw)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestEpayNotifyCreditsOrderBonusOnceAndIgnoresLaterTierChanges(t *testing.T) {
	setupEpayNotifyTest(t)
	setTopUpBonusTiersForTest(t, map[int]float64{10: 50})

	user := model.User{Username: "epay_bonus_buyer", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	paidQuota := 10 * 500000
	bonus, err := topUpBonusQuota(10, paidQuota)
	require.NoError(t, err)
	require.EqualValues(t, paidQuota/2, bonus)

	order := model.TopUp{
		UserId: user.Id, Amount: 10, Money: 10, TradeNo: "USR3NOEPAYBONUS1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending, BonusQuota: bonus,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	setTopUpBonusTiersForTest(t, map[int]float64{10: 200})

	valid := signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)
	require.Equal(t, "success", postEpayNotify(t, valid))
	require.Equal(t, paidQuota+paidQuota/2, userQuotaForEpayNotifyTest(t, user.Id))

	require.Equal(t, "success", postEpayNotify(t, valid))
	require.Equal(t, paidQuota+paidQuota/2, userQuotaForEpayNotifyTest(t, user.Id))

	var credit model.QuotaCredit
	require.NoError(t, model.DB.Where("user_id = ? AND reference = ?", user.Id, order.TradeNo).First(&credit).Error)
	assert.EqualValues(t, paidQuota+paidQuota/2, credit.Delta)
}

func TestRequestEpayStoresBonusThenNotifyCreditsPaidPlusBonus(t *testing.T) {
	setupEpayNotifyTest(t)
	setTopUpBonusTiersForTest(t, map[int]float64{100: 10, 500: 20})
	oldPrice, oldMinTopUp := operation_setting.Price, operation_setting.MinTopUp
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	operation_setting.Price, operation_setting.MinTopUp = 1, 1
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		operation_setting.Price, operation_setting.MinTopUp = oldPrice, oldMinTopUp
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	testCases := []struct {
		name      string
		amount    int64
		wantBonus int64
	}{
		{name: "below threshold gets no bonus", amount: 99, wantBonus: 0},
		{name: "first tier", amount: 100, wantBonus: 100 * 500000 / 10},
		{name: "second tier", amount: 600, wantBonus: 600 * 500000 / 5},
	}
	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			user := model.User{Username: "epay_flow_" + strconv.Itoa(i), AffCode: "epay_flow_" + strconv.Itoa(i), Password: "password123", Group: "default", Status: common.UserStatusEnabled}
			require.NoError(t, model.DB.Create(&user).Error)

			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay",
				strings.NewReader(`{"amount":`+strconv.FormatInt(tc.amount, 10)+`,"payment_method":"alipay"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", user.Id)
			RequestEpay(c)
			require.Contains(t, recorder.Body.String(), `"message":"success"`, recorder.Body.String())

			var order model.TopUp
			require.NoError(t, model.DB.Where("user_id = ?", user.Id).First(&order).Error)
			assert.Equal(t, tc.amount, order.Amount)
			assert.Equal(t, tc.wantBonus, order.BonusQuota)

			paid := signedEpayNotifyParams(order.TradeNo, "alipay", strconv.FormatFloat(order.Money, 'f', 2, 64), epayNotifyTestKey)
			require.Equal(t, "success", postEpayNotify(t, paid))
			assert.EqualValues(t, tc.amount*500000+tc.wantBonus, userQuotaForEpayNotifyTest(t, user.Id))
		})
	}
}

func TestEpayNotifyRejectsNegativeStoredBonus(t *testing.T) {
	setupEpayNotifyTest(t)

	user := model.User{Username: "epay_negative_bonus", Password: "password123", Quota: 7, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, Amount: 10, Money: 10, TradeNo: "USR4NOEPAYNEG1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending, BonusQuota: -1_000_000,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	require.Equal(t, "fail", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)))
	require.Equal(t, 7, userQuotaForEpayNotifyTest(t, user.Id))
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(order.TradeNo).Status)
}

func TestEpayNotifyRejectsWxPayOrderSettledAsAlipay(t *testing.T) {
	setupEpayNotifyTest(t)

	user := model.User{Username: "epay_wx_buyer", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, Amount: 5, Money: 5, TradeNo: "USR2NOEPAYWX1",
		PaymentMethod: "wxpay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	require.Equal(t, "fail", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "5.00", epayNotifyTestKey)))
	require.Equal(t, 0, userQuotaForEpayNotifyTest(t, user.Id))

	require.Equal(t, "success", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "wxpay", "5.00", epayNotifyTestKey)))
	require.Equal(t, 5*500000, userQuotaForEpayNotifyTest(t, user.Id))
}

func setInviterTopUpRewardPercentForTest(t *testing.T, percent float64) {
	t.Helper()
	original := common.InviterTopUpRewardPercent
	common.InviterTopUpRewardPercent = percent
	t.Cleanup(func() { common.InviterTopUpRewardPercent = original })
}

func affQuotaForEpayNotifyTest(t *testing.T, userID int) (int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("aff_quota", "aff_history").First(&user, userID).Error)
	return user.AffQuota, user.AffHistoryQuota
}

func TestEpayNotifyRewardsInviterWithShareOfActualPaymentOnce(t *testing.T) {
	setupEpayNotifyTest(t)
	setInviterTopUpRewardPercentForTest(t, 10)
	setTopUpBonusTiersForTest(t, map[int]float64{10: 50})
	oldPrice := operation_setting.Price
	operation_setting.Price = 7
	t.Cleanup(func() { operation_setting.Price = oldPrice })

	inviter := model.User{Username: "epay_inviter", AffCode: "epay_inviter", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&inviter).Error)
	invitee := model.User{Username: "epay_invitee", AffCode: "epay_invitee", Password: "password123", Status: common.UserStatusEnabled, InviterId: inviter.Id}
	require.NoError(t, model.DB.Create(&invitee).Error)
	stranger := model.User{Username: "epay_stranger", AffCode: "epay_stranger", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&stranger).Error)

	// Amount 10 at a 20% discount: the user actually paid 56 (8 units of 7).
	// The promotional bonus is not money paid, so it never earns a reward.
	invited := model.TopUp{
		UserId: invitee.Id, Amount: 10, Money: 56, TradeNo: "USR5NOEPAYINV1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending, BonusQuota: 5 * 500000,
	}
	uninvited := model.TopUp{
		UserId: stranger.Id, Amount: 10, Money: 70, TradeNo: "USR6NOEPAYINV2",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, model.DB.Create(&invited).Error)
	require.NoError(t, model.DB.Create(&uninvited).Error)

	wantReward := 8 * 500000 / 10
	paid := signedEpayNotifyParams(invited.TradeNo, "alipay", "56.00", epayNotifyTestKey)
	require.Equal(t, "success", postEpayNotify(t, paid))
	affQuota, affHistory := affQuotaForEpayNotifyTest(t, inviter.Id)
	assert.Equal(t, wantReward, affQuota)
	assert.Equal(t, wantReward, affHistory)
	assert.Equal(t, 0, userQuotaForEpayNotifyTest(t, inviter.Id), "the reward goes to the referral balance, not the wallet")

	require.Equal(t, "success", postEpayNotify(t, paid), "gateway retries must not reward twice")
	affQuota, _ = affQuotaForEpayNotifyTest(t, inviter.Id)
	assert.Equal(t, wantReward, affQuota)

	require.Equal(t, "success", postEpayNotify(t, signedEpayNotifyParams(uninvited.TradeNo, "alipay", "70.00", epayNotifyTestKey)))
	affQuota, _ = affQuotaForEpayNotifyTest(t, inviter.Id)
	assert.Equal(t, wantReward, affQuota, "a user who registered without a code rewards nobody")
}

func TestEpayNotifySkipsInviterRewardWhenPercentIsZero(t *testing.T) {
	setupEpayNotifyTest(t)
	setInviterTopUpRewardPercentForTest(t, 0)

	inviter := model.User{Username: "epay_inviter_off", AffCode: "epay_inviter_off", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&inviter).Error)
	invitee := model.User{Username: "epay_invitee_off", AffCode: "epay_invitee_off", Password: "password123", Status: common.UserStatusEnabled, InviterId: inviter.Id}
	require.NoError(t, model.DB.Create(&invitee).Error)
	order := model.TopUp{
		UserId: invitee.Id, Amount: 10, Money: 10, TradeNo: "USR7NOEPAYINV3",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	require.Equal(t, "success", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)))
	affQuota, affHistory := affQuotaForEpayNotifyTest(t, inviter.Id)
	assert.Zero(t, affQuota)
	assert.Zero(t, affHistory)
}

func TestUpdateOptionRejectsOutOfRangeInviterTopUpRewardPercent(t *testing.T) {
	setupEpayNotifyTest(t)
	for _, value := range []string{`-1`, `100.5`, `"abc"`, `"NaN"`} {
		t.Run(value, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/option/",
				strings.NewReader(`{"key":"InviterTopUpRewardPercent","value":`+value+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			UpdateOption(c)
			assert.Contains(t, recorder.Body.String(), `"success":false`)
		})
	}
}

func TestEpayNotifyRequiresGatewayConfirmationBeforeCrediting(t *testing.T) {
	setupEpayNotifyTest(t)

	paidOrder := func(tradeNo string) map[string]any {
		return map[string]any{
			"code": 1, "status": 1, "pid": operation_setting.EpayId,
			"trade_no": "GW" + tradeNo, "out_trade_no": tradeNo, "money": "10.00",
		}
	}
	testCases := []struct {
		name   string
		mutate func(response map[string]any)
	}{
		{name: "gateway reports unpaid", mutate: func(r map[string]any) { r["status"] = 0 }},
		{name: "gateway amount differs", mutate: func(r map[string]any) { r["money"] = "0.01" }},
		{name: "gateway trade number differs from callback", mutate: func(r map[string]any) { r["trade_no"] = "GW-OTHER" }},
		{name: "gateway trade number missing", mutate: func(r map[string]any) { delete(r, "trade_no") }},
		{name: "gateway merchant differs", mutate: func(r map[string]any) { r["pid"] = "9999" }},
		{name: "gateway answers for another order", mutate: func(r map[string]any) { r["out_trade_no"] = "USR0NOOTHER" }},
		{name: "gateway query fails", mutate: func(r map[string]any) { r["code"] = -1; r["msg"] = "订单号不存在" }},
	}
	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			user := model.User{Username: "epay_confirm_" + strconv.Itoa(i), AffCode: "epay_confirm_" + strconv.Itoa(i), Password: "password123", Status: common.UserStatusEnabled}
			require.NoError(t, model.DB.Create(&user).Error)
			order := model.TopUp{
				UserId: user.Id, Amount: 10, Money: 10, TradeNo: "USR" + strconv.Itoa(user.Id) + "NOCONFIRM" + strconv.Itoa(i),
				PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
				CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
			}
			require.NoError(t, model.DB.Create(&order).Error)

			response := paidOrder(order.TradeNo)
			tc.mutate(response)
			setFakeEpayGatewayOrder(t, order.TradeNo, response)

			signed := signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)
			require.Equal(t, "fail", postEpayNotify(t, signed))
			assert.Zero(t, userQuotaForEpayNotifyTest(t, user.Id))
			assert.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(order.TradeNo).Status)

			// The gateway retries the callback; once it confirms the payment the
			// order is credited exactly as it would have been.
			setFakeEpayGatewayOrder(t, order.TradeNo, paidOrder(order.TradeNo))
			require.Equal(t, "success", postEpayNotify(t, signed))
			assert.Equal(t, 10*500000, userQuotaForEpayNotifyTest(t, user.Id))
		})
	}
}

func TestEpayNotifyAcceptsGatewayStringFields(t *testing.T) {
	setupEpayNotifyTest(t)

	user := model.User{Username: "epay_string_fields", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, Amount: 3, Money: 2.5, TradeNo: "USR9NOSTRINGS1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
		CreateTime: common.GetTimestamp(), Status: common.TopUpStatusPending,
	}
	require.NoError(t, model.DB.Create(&order).Error)
	setFakeEpayGatewayOrder(t, order.TradeNo, map[string]any{
		"code": "1", "status": "1", "pid": operation_setting.EpayId,
		"trade_no": "GW" + order.TradeNo, "out_trade_no": order.TradeNo, "money": "2.5",
	})

	require.Equal(t, "success", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "2.50", epayNotifyTestKey)))
	assert.Equal(t, 3*500000, userQuotaForEpayNotifyTest(t, user.Id))
}

func TestSubscriptionEpayNotifyRequiresGatewayConfirmation(t *testing.T) {
	setupEpayNotifyTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}))

	user := model.User{Username: "epay_sub_buyer", Password: "password123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	plan := model.SubscriptionPlan{
		Title: "Epay Sub", PriceAmount: 9.99, Currency: "CNY",
		DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1, Enabled: true, TotalAmount: 1000,
	}
	require.NoError(t, model.DB.Create(&plan).Error)
	order := model.SubscriptionOrder{
		UserId: user.Id, PlanId: plan.Id, Money: 9.99, TradeNo: "SUBUSR1NOEPAYSUB1",
		PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay, Status: common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	postSubscriptionNotify := func(form url.Values) string {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/subscription/epay/notify", strings.NewReader(form.Encode()))
		c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		SubscriptionEpayNotify(c)
		return recorder.Body.String()
	}
	countSubscriptions := func() int64 {
		var count int64
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
		return count
	}

	signed := signedEpayNotifyParams(order.TradeNo, "alipay", "9.99", epayNotifyTestKey)
	setFakeEpayGatewayOrder(t, order.TradeNo, map[string]any{
		"code": 1, "status": 0, "pid": operation_setting.EpayId,
		"trade_no": "GW" + order.TradeNo, "out_trade_no": order.TradeNo, "money": "9.99",
	})
	require.Equal(t, "fail", postSubscriptionNotify(signed))
	assert.Zero(t, countSubscriptions())
	assert.Equal(t, common.TopUpStatusPending, model.GetSubscriptionOrderByTradeNo(order.TradeNo).Status)

	fakeEpayGatewayOrders.Delete(order.TradeNo)
	require.Equal(t, "success", postSubscriptionNotify(signed))
	assert.EqualValues(t, 1, countSubscriptions())
	require.Equal(t, "success", postSubscriptionNotify(signed), "gateway retries must be acknowledged")
	assert.EqualValues(t, 1, countSubscriptions())
}

func TestRequestEpayFeeIsPaidButNeverCreditedOrRewarded(t *testing.T) {
	setupEpayNotifyTest(t)
	setInviterTopUpRewardPercentForTest(t, 10)
	paymentSetting := operation_setting.GetPaymentSetting()
	oldPrice, oldMinTopUp := operation_setting.Price, operation_setting.MinTopUp
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldEnabled, oldThreshold, oldRate := paymentSetting.EpayFeeEnabled, paymentSetting.EpayFeeThreshold, paymentSetting.EpayFeeRate
	operation_setting.Price, operation_setting.MinTopUp = 1, 1
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	paymentSetting.EpayFeeEnabled, paymentSetting.EpayFeeThreshold, paymentSetting.EpayFeeRate = true, 50, 0.6
	t.Cleanup(func() {
		operation_setting.Price, operation_setting.MinTopUp = oldPrice, oldMinTopUp
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
		paymentSetting.EpayFeeEnabled, paymentSetting.EpayFeeThreshold, paymentSetting.EpayFeeRate = oldEnabled, oldThreshold, oldRate
	})

	inviter := model.User{Username: "epay_fee_inviter", AffCode: "epay_fee_inviter", Password: "password123", Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&inviter).Error)
	invitee := model.User{Username: "epay_fee_invitee", AffCode: "epay_fee_invitee", Password: "password123", Group: "default", Status: common.UserStatusEnabled, InviterId: inviter.Id}
	require.NoError(t, model.DB.Create(&invitee).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay", strings.NewReader(`{"amount":10,"payment_method":"alipay"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", invitee.Id)
	RequestEpay(c)
	require.Contains(t, recorder.Body.String(), `"message":"success"`, recorder.Body.String())

	var order model.TopUp
	require.NoError(t, model.DB.Where("user_id = ?", invitee.Id).First(&order).Error)
	assert.InDelta(t, 10.06, order.Money, 1e-9)
	assert.InDelta(t, 0.06, order.Fee, 1e-9)

	// The gateway reporting a payment without the fee is rejected.
	setFakeEpayGatewayOrder(t, order.TradeNo, map[string]any{
		"code": 1, "status": 1, "pid": 1000, "trade_no": "GW" + order.TradeNo, "out_trade_no": order.TradeNo, "money": "10.00",
	})
	require.Equal(t, "fail", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "10.00", epayNotifyTestKey)))
	assert.Equal(t, 0, userQuotaForEpayNotifyTest(t, invitee.Id))
	fakeEpayGatewayOrders.Delete(order.TradeNo)

	require.Equal(t, "success", postEpayNotify(t, signedEpayNotifyParams(order.TradeNo, "alipay", "10.06", epayNotifyTestKey)))
	assert.Equal(t, 10*500000, userQuotaForEpayNotifyTest(t, invitee.Id), "the fee never adds quota")
	affQuota, affHistory := affQuotaForEpayNotifyTest(t, inviter.Id)
	assert.Equal(t, 10*500000/10, affQuota, "the reward is a share of the 10 paid for quota, not of the fee")
	assert.Equal(t, 10*500000/10, affHistory)
}

type epayCheckoutResult struct {
	Success       bool
	MessageKey    string         `json:"message_key"`
	MessageParams map[string]any `json:"message_params"`
}

// setupEpayCheckoutRulesTest configures a USD-display site with a minimum
// top-up of 10, both WeChat/Alipay rules at their defaults and the custom1
// site-defined Epay method.
func setupEpayCheckoutRulesTest(t *testing.T) {
	t.Helper()
	setupEpayNotifyTest(t)
	paymentSetting := operation_setting.GetPaymentSetting()
	oldPrice, oldMinTopUp := operation_setting.Price, operation_setting.MinTopUp
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldMultiple := paymentSetting.EpayMultipleMinTopUpEnabled
	oldLimit, oldWindow, oldMax := paymentSetting.EpayOrderLimitEnabled, paymentSetting.EpayOrderLimitWindowMinutes, paymentSetting.EpayOrderLimitMaxUnpaid
	operation_setting.Price, operation_setting.MinTopUp = 1, 10
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	paymentSetting.EpayMultipleMinTopUpEnabled = true
	paymentSetting.EpayOrderLimitEnabled, paymentSetting.EpayOrderLimitWindowMinutes, paymentSetting.EpayOrderLimitMaxUnpaid = true, 60, 3
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}, {"type": "wxpay"}, {"type": "custom1"}}
	t.Cleanup(func() {
		operation_setting.Price, operation_setting.MinTopUp = oldPrice, oldMinTopUp
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
		paymentSetting.EpayMultipleMinTopUpEnabled = oldMultiple
		paymentSetting.EpayOrderLimitEnabled, paymentSetting.EpayOrderLimitWindowMinutes, paymentSetting.EpayOrderLimitMaxUnpaid = oldLimit, oldWindow, oldMax
	})
}

func createEpayCheckoutUser(t *testing.T, name string) model.User {
	t.Helper()
	user := model.User{Username: name, AffCode: name, Password: "password123", Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	return user
}

func requestEpayCheckout(t *testing.T, userID int, body string) epayCheckoutResult {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", userID)
	RequestEpay(c)
	var result epayCheckoutResult
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result), recorder.Body.String())
	var envelope struct {
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	result.Success = envelope.Message == "success"
	return result
}

func countEpayCheckoutOrders(t *testing.T, userID int) int64 {
	t.Helper()
	var count int64
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("user_id = ?", userID).Count(&count).Error)
	return count
}

func seedEpayCheckoutOrder(t *testing.T, userID int, method string, status string, createTime int64) {
	t.Helper()
	order := model.TopUp{
		UserId: userID, Amount: 10, Money: 10, TradeNo: "SEED" + common.GetRandomString(16),
		PaymentMethod: method, PaymentProvider: model.PaymentProviderEpay, Status: status, CreateTime: createTime,
	}
	require.NoError(t, model.DB.Create(&order).Error)
}

func TestRequestEpayAmountMultipleRuleOnlyAppliesToWeChatAndAlipay(t *testing.T) {
	setupEpayCheckoutRulesTest(t)
	const multipleKey = "Amount must be a multiple of {{min}}. Current {{input}}; enter {{lower}} or {{upper}}."
	testCases := []struct {
		name       string
		method     string
		amount     string
		multipleOn bool
		wantKey    string
		wantParams map[string]any
	}{
		{name: "wxpay 10 passes", method: "wxpay", amount: "10", multipleOn: true},
		{name: "alipay 20 passes", method: "alipay", amount: "20", multipleOn: true},
		{name: "alipay 30 passes", method: "alipay", amount: "30", multipleOn: true},
		{name: "alipay 15 is not a multiple", method: "alipay", amount: "15", multipleOn: true, wantKey: multipleKey,
			wantParams: map[string]any{"min": float64(10), "input": float64(15), "lower": float64(10), "upper": float64(20)}},
		{name: "wxpay 35 suggests the neighbouring multiples", method: "wxpay", amount: "35", multipleOn: true, wantKey: multipleKey,
			wantParams: map[string]any{"min": float64(10), "input": float64(35), "lower": float64(30), "upper": float64(40)}},
		{name: "below the minimum wins over the multiple rule", method: "alipay", amount: "5", multipleOn: true,
			wantKey: "Top-up amount cannot be less than {{min}}", wantParams: map[string]any{"min": float64(10)}},
		{name: "zero is an invalid amount", method: "alipay", amount: "0", multipleOn: true, wantKey: "Invalid top-up amount"},
		{name: "fraction is not a whole number", method: "wxpay", amount: "15.5", multipleOn: true, wantKey: "Amount must be a whole number"},
		{name: "trailing zero fraction is not a whole number", method: "alipay", amount: "20.0", multipleOn: true, wantKey: "Amount must be a whole number"},
		{name: "rule off accepts 15", method: "alipay", amount: "15", multipleOn: false},
		{name: "rule off still rejects fractions", method: "alipay", amount: "15.5", multipleOn: false, wantKey: "Amount must be a whole number"},
		{name: "custom1 15 is accepted", method: "custom1", amount: "15", multipleOn: true},
		{name: "custom1 fraction keeps the old invalid parameters answer", method: "custom1", amount: "15.5", multipleOn: true, wantKey: "Invalid parameters"},
	}
	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.GetPaymentSetting().EpayMultipleMinTopUpEnabled = tc.multipleOn
			user := createEpayCheckoutUser(t, "epay_multiple_"+strconv.Itoa(i))
			result := requestEpayCheckout(t, user.Id, `{"amount":`+tc.amount+`,"payment_method":"`+tc.method+`"}`)
			if tc.wantKey == "" {
				require.True(t, result.Success, "%+v", result)
				assert.EqualValues(t, 1, countEpayCheckoutOrders(t, user.Id))
				return
			}
			assert.False(t, result.Success)
			assert.Equal(t, tc.wantKey, result.MessageKey)
			if tc.wantParams != nil {
				assert.Equal(t, tc.wantParams, result.MessageParams)
			}
			assert.EqualValues(t, 0, countEpayCheckoutOrders(t, user.Id))
		})
	}
}

func TestRequestEpayOrderLimitCountsUnpaidWeChatAndAlipayOrders(t *testing.T) {
	setupEpayCheckoutRulesTest(t)
	now := time.Now().Unix()
	const limitKey = model.EpayOrderLimitMessageKey

	t.Run("three unpaid orders in the window block the fourth", func(t *testing.T) {
		user := createEpayCheckoutUser(t, "epay_limit_blocked")
		seedEpayCheckoutOrder(t, user.Id, "wxpay", common.TopUpStatusCancelled, now-600)
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusExpired, now-300)
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusPending, now-60)

		for _, method := range []string{"alipay", "wxpay"} {
			result := requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"`+method+`"}`)
			assert.False(t, result.Success)
			assert.Equal(t, limitKey, result.MessageKey)
			// The oldest counted order leaves the 60-minute window first.
			assert.EqualValues(t, now-600+3600, result.MessageParams["release_at"])
		}
		custom := requestEpayCheckout(t, user.Id, `{"amount":15,"payment_method":"custom1"}`)
		assert.True(t, custom.Success, "custom1 is never limited: %+v", custom)
	})

	t.Run("a successful order does not count", func(t *testing.T) {
		user := createEpayCheckoutUser(t, "epay_limit_success")
		seedEpayCheckoutOrder(t, user.Id, "wxpay", common.TopUpStatusCancelled, now-600)
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusSuccess, now-300)
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusExpired, now-60)
		assert.True(t, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"alipay"}`).Success)
	})

	t.Run("custom1 orders never trigger the limit", func(t *testing.T) {
		user := createEpayCheckoutUser(t, "epay_limit_custom")
		for range 5 {
			seedEpayCheckoutOrder(t, user.Id, "custom1", common.TopUpStatusCancelled, now-60)
		}
		assert.True(t, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"wxpay"}`).Success)
	})

	t.Run("orders that left the window no longer count", func(t *testing.T) {
		user := createEpayCheckoutUser(t, "epay_limit_window")
		for range 3 {
			seedEpayCheckoutOrder(t, user.Id, "wxpay", common.TopUpStatusExpired, now-3601)
		}
		assert.True(t, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"alipay"}`).Success)
	})

	t.Run("the limit is checked before the single pending WeChat order rule", func(t *testing.T) {
		user := createEpayCheckoutUser(t, "epay_limit_pending_wx")
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-120)
		seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-90)
		seedEpayCheckoutOrder(t, user.Id, "wxpay", common.TopUpStatusPending, now-30)
		assert.Equal(t, limitKey, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"wxpay"}`).MessageKey)
	})

	t.Run("an administrator release only counts later orders", func(t *testing.T) {
		admin := createEpayCheckoutUser(t, "epay_limit_admin")
		user := createEpayCheckoutUser(t, "epay_limit_released")
		for range 3 {
			seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-120)
		}
		release, err := model.ReleaseEpayOrderLimit(user.Id, admin.Id, "  contacted support  ")
		require.NoError(t, err)
		assert.Equal(t, 3, release.OrderCountAtRelease)
		assert.Equal(t, "contacted support", release.Note)
		_, err = model.ReleaseEpayOrderLimit(user.Id, admin.Id, "")
		var notLimited *common.Message
		require.ErrorAs(t, err, &notLimited)
		assert.Equal(t, "This user is not currently limited", notLimited.Key)

		// Orders after the release count again and limit the user again.
		require.NoError(t, model.DB.Model(&model.TopUpLimitRelease{}).Where("id = ?", release.Id).Update("released_at", now-100).Error)
		for range 3 {
			assert.True(t, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"alipay"}`).Success)
		}
		assert.Equal(t, limitKey, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"alipay"}`).MessageKey)
	})

	t.Run("limit off lets every order through", func(t *testing.T) {
		operation_setting.GetPaymentSetting().EpayOrderLimitEnabled = false
		t.Cleanup(func() { operation_setting.GetPaymentSetting().EpayOrderLimitEnabled = true })
		user := createEpayCheckoutUser(t, "epay_limit_off")
		for range 4 {
			seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-60)
		}
		assert.True(t, requestEpayCheckout(t, user.Id, `{"amount":10,"payment_method":"alipay"}`).Success)
	})
}

// The fast pre-check reads without locks; the count inside the order
// transaction must still stop two concurrent checkouts from both passing.
func TestRequestEpayOrderLimitHoldsUnderConcurrentCheckouts(t *testing.T) {
	setupEpayCheckoutRulesTest(t)
	sqlDB, err := model.DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	now := time.Now().Unix()
	user := createEpayCheckoutUser(t, "epay_limit_concurrent")
	seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-60)
	seedEpayCheckoutOrder(t, user.Id, "alipay", common.TopUpStatusCancelled, now-30)

	for round := range 5 {
		results := make([]error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() {
				<-start
				results[i] = model.CreateEpayTopUpWithinOrderLimit(&model.TopUp{
					UserId: user.Id, Amount: 10, Money: 10, TradeNo: "EPAYCONCURRENT" + strconv.Itoa(round) + "-" + strconv.Itoa(i),
					PaymentMethod: "alipay", PaymentProvider: model.PaymentProviderEpay,
					Status: common.TopUpStatusPending, CreateTime: now,
				})
			})
		}
		close(start)
		wg.Wait()
		succeeded := 0
		for _, result := range results {
			if result == nil {
				succeeded++
				continue
			}
			var message *common.Message
			require.ErrorAs(t, result, &message, "round %d: %v", round, result)
			assert.Equal(t, model.EpayOrderLimitMessageKey, message.Key)
		}
		wantSucceeded := 0
		if round == 0 {
			wantSucceeded = 1
		}
		assert.Equal(t, wantSucceeded, succeeded, "round %d", round)
	}
	assert.EqualValues(t, 3, countEpayCheckoutOrders(t, user.Id))
}

func TestEpayOrderLimitAdminRoutes(t *testing.T) {
	setupEpayCheckoutRulesTest(t)
	signIn := func(username string, role int) (model.User, string) {
		user := model.User{Username: username, AffCode: username, Password: "unused", Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, model.DB.Create(&user).Error)
		require.NoError(t, model.PublishUserAuthCache(user.Id))
		bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "epay-limit-test")
		require.NoError(t, err)
		return user, bundle.AccessToken
	}
	_, userToken := signIn("epay_limit_member", common.RoleCommonUser)
	admin, adminToken := signIn("epay_limit_operator", common.RoleAdminUser)
	limited := createEpayCheckoutUser(t, "epay_limit_target")
	now := time.Now().Unix()
	for range 3 {
		seedEpayCheckoutOrder(t, limited.Id, "wxpay", common.TopUpStatusExpired, now-60)
	}

	router := gin.New()
	router.Use(middleware.RequestId())
	router.GET("/api/user/topup/pay-limits", middleware.AdminAuth(), ListEpayOrderLimitedUsers)
	router.POST("/api/user/topup/pay-limits/release", middleware.AdminAuth(), ReleaseEpayOrderLimit)
	router.GET("/api/user/topup/pay-limits/releases", middleware.AdminAuth(), ListTopUpLimitReleases)
	perform := func(method, path, token, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		return recorder
	}

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/user/topup/pay-limits"},
		{http.MethodPost, "/api/user/topup/pay-limits/release"},
		{http.MethodGet, "/api/user/topup/pay-limits/releases"},
	} {
		assert.Equal(t, http.StatusForbidden, perform(route.method, route.path, userToken, `{"user_id":1}`).Code, route.path)
	}

	var listed struct {
		Data struct {
			Total int                          `json:"total"`
			Items []model.EpayOrderLimitedUser `json:"items"`
		} `json:"data"`
	}
	list := perform(http.MethodGet, "/api/user/topup/pay-limits?keyword=limit_target", adminToken, "")
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &listed))
	require.Len(t, listed.Data.Items, 1, list.Body.String())
	assert.Equal(t, 1, listed.Data.Total)
	assert.Equal(t, limited.Id, listed.Data.Items[0].UserId)
	assert.Equal(t, 3, listed.Data.Items[0].UnpaidCount)
	assert.Equal(t, now-60+3600, listed.Data.Items[0].ReleaseAt)
	assert.False(t, listed.Data.Items[0].Released)

	list = perform(http.MethodGet, "/api/user/topup/pay-limits?keyword=no_such_user", adminToken, "")
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &listed))
	assert.Empty(t, listed.Data.Items)

	released := perform(http.MethodPost, "/api/user/topup/pay-limits/release", adminToken, `{"user_id":`+strconv.Itoa(limited.Id)+`,"note":"verified"}`)
	require.Contains(t, released.Body.String(), `"success":true`, released.Body.String())
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "topup.limit_release").Take(&audit).Error)
	assert.Equal(t, admin.Id, audit.UserId)

	list = perform(http.MethodGet, "/api/user/topup/pay-limits?keyword="+strconv.Itoa(limited.Id), adminToken, "")
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &listed))
	require.Len(t, listed.Data.Items, 1)
	assert.True(t, listed.Data.Items[0].Released)

	history := perform(http.MethodGet, "/api/user/topup/pay-limits/releases?user_id="+strconv.Itoa(limited.Id), adminToken, "")
	var records struct {
		Data struct {
			Items []model.TopUpLimitReleaseRecord `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(history.Body.Bytes(), &records))
	require.Len(t, records.Data.Items, 1)
	assert.Equal(t, "epay_limit_operator", records.Data.Items[0].OperatorUsername)
	assert.Equal(t, "epay_limit_target", records.Data.Items[0].Username)
	assert.Equal(t, 3, records.Data.Items[0].OrderCountAtRelease)
	assert.Equal(t, "verified", records.Data.Items[0].Note)
}

func TestValidateEpayOrderLimitOption(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		valid      bool
	}{
		{"payment_setting.epay_order_limit_window_minutes", "60", true},
		{"payment_setting.epay_order_limit_window_minutes", "0", false},
		{"payment_setting.epay_order_limit_window_minutes", "1441", false},
		{"payment_setting.epay_order_limit_window_minutes", "1.5", false},
		{"payment_setting.epay_order_limit_max_unpaid", "1", true},
		{"payment_setting.epay_order_limit_max_unpaid", "0", false},
		{"payment_setting.epay_order_limit_max_unpaid", "101", false},
	} {
		err := operation_setting.ValidateEpayOrderLimitOption(tc.key, tc.value)
		assert.Equal(t, tc.valid, err == nil, "%s=%s", tc.key, tc.value)
	}
}

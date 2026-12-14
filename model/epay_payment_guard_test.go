package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func cleanupEpayPaymentGuard(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		DB.Exec("DELETE FROM epay_qr_tokens")
		DB.Exec("DELETE FROM epay_payment_payers")
		DB.Exec("DELETE FROM epay_payer_bans")
	})
}

func insertEpayGuardUser(t *testing.T, id int, status int) *User {
	t.Helper()
	user := &User{
		Id:       id,
		Username: fmt.Sprintf("epay_guard_user_%d", id),
		AffCode:  fmt.Sprintf("AFF%d", id),
		Status:   status,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

func TestEpayQRTokenBindsOneSessionAndRevokesPreviousCodes(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	const tradeNo = "QR-TOKEN-1"

	first, err := CreateEpayQRToken(tradeNo, 1, "wxpay", 60)
	require.NoError(t, err)
	second, err := CreateEpayQRToken(tradeNo, 1, "wxpay", 60)
	require.NoError(t, err)

	var stored EpayQRToken
	require.NoError(t, DB.Where("token = ?", first.Token).Take(&stored).Error)
	assert.Equal(t, EpayQRTokenStatusRevoked, stored.Status)

	_, err = OpenEpayQRToken(first.Token, HashEpayQRSession("s1"), "10.0.0.1", true)
	assert.ErrorIs(t, err, ErrEpayQRTokenRevoked)

	session := HashEpayQRSession("s1")
	entry, err := OpenEpayQRToken(second.Token, session, "10.0.0.1", true)
	require.NoError(t, err)
	assert.True(t, entry.BoundSession)
	assert.Equal(t, EpayQREntryRedirect, entry.State)
	assert.Equal(t, EpayQRTokenStatusConsumed, entry.Token.Status)

	// Re-opening the same link from the bound session keeps working.
	entry, err = OpenEpayQRToken(second.Token, session, "10.0.0.1", true)
	require.NoError(t, err)
	assert.False(t, entry.BoundSession)
	assert.Equal(t, EpayQREntryRedirect, entry.State)

	// A screenshot opened elsewhere waits for the desktop confirm code.
	other := HashEpayQRSession("s2")
	entry, err = OpenEpayQRToken(second.Token, other, "10.0.0.2", true)
	require.NoError(t, err)
	assert.Equal(t, EpayQREntryConfirmRequired, entry.State)
	code := entry.Token.ConfirmCode

	// The same device keeps seeing its code while it waits.
	entry, err = OpenEpayQRToken(second.Token, other, "10.0.0.2", true)
	require.NoError(t, err)
	assert.Equal(t, EpayQREntryWaiting, entry.State)

	_, err = ConfirmEpayQRToken(second.Token, other, "00000000")
	assert.ErrorIs(t, err, ErrEpayQRTokenConfirmInvalid)

	var afterFailed EpayQRToken
	require.NoError(t, DB.Where("token = ?", second.Token).Take(&afterFailed).Error)
	assert.Equal(t, 1, afterFailed.ConfirmAttempts)

	confirmed, err := ConfirmEpayQRToken(second.Token, other, code)
	require.NoError(t, err)
	assert.Equal(t, other, confirmed.SessionHash)
	assert.Equal(t, EpayQRTokenStatusConfirmed, confirmed.Status)

	// The approved session now owns the token.
	entry, err = OpenEpayQRToken(second.Token, other, "10.0.0.2", true)
	require.NoError(t, err)
	assert.Equal(t, EpayQREntryRedirect, entry.State)

	// A third device does not inherit the approval.
	_, err = OpenEpayQRToken(second.Token, HashEpayQRSession("s3"), "10.0.0.3", false)
	assert.ErrorIs(t, err, ErrEpayQRTokenSessionTaken)
}

func TestEpayQRTokenExpiresAndOnlyActiveTokensSurviveCleanup(t *testing.T) {
	cleanupEpayPaymentGuard(t)

	token, err := CreateEpayQRToken("QR-TOKEN-2", 1, "alipay", 60)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&EpayQRToken{}).Where("id = ?", token.Id).
		Update("expires_at", common.GetTimestamp()-1).Error)

	_, err = OpenEpayQRToken(token.Token, HashEpayQRSession("s1"), "10.0.0.1", false)
	assert.ErrorIs(t, err, ErrEpayQRTokenExpired)

	var expired EpayQRToken
	require.NoError(t, DB.Where("token = ?", token.Token).Take(&expired).Error)
	assert.Equal(t, EpayQRTokenStatusExpired, expired.Status)

	active, err := CreateEpayQRToken("QR-TOKEN-3", 1, "alipay", 60)
	require.NoError(t, err)
	deleted, err := CleanupEpayQRTokens(common.GetTimestamp() + EpayQRTokenRetentionDays*24*60*60 + 60)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)

	var count int64
	require.NoError(t, DB.Model(&EpayQRToken{}).Where("token = ?", active.Token).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// insertEpayScanTopUp stores the pending order a scanned code points at.
func insertEpayScanTopUp(t *testing.T, tradeNo string, qrCode string) *TopUp {
	t.Helper()
	topUp := &TopUp{
		UserId:          1,
		Amount:          10,
		Money:           10,
		TradeNo:         tradeNo,
		PaymentMethod:   "alipay",
		PaymentProvider: PaymentProviderEpay,
		CreateTime:      common.GetTimestamp(),
		Status:          common.TopUpStatusPending,
		QRCode:          qrCode,
	}
	require.NoError(t, DB.Create(topUp).Error)
	t.Cleanup(func() { DB.Where("trade_no = ?", tradeNo).Delete(&TopUp{}) })
	return topUp
}

// A scanned code is opened by apps that fetch the link before the payer taps
// their preview card, and those fetches carry no scanner session. Without the
// confirm handshake the code is only a deadline-bound alias of the order's
// gateway link, so every opening must reach the gateway and leave the code
// usable until it expires.
func TestResolveEpayQRScanLinkServesEveryScannerUntilTheDeadline(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	topUp := insertEpayScanTopUp(t, "QR-SCAN-1", "https://gateway.example.com/pay/submit/1/")
	token, err := CreateEpayQRToken(topUp.TradeNo, 1, "alipay", 60)
	require.NoError(t, err)

	for range 2 {
		link, err := ResolveEpayQRScanLink(token.Token, common.GetTimestamp())
		require.NoError(t, err)
		assert.Equal(t, topUp.QRCode, link)
	}

	var stored EpayQRToken
	require.NoError(t, DB.Where("token = ?", token.Token).Take(&stored).Error)
	assert.Equal(t, EpayQRTokenStatusActive, stored.Status)
	assert.Empty(t, stored.SessionHash)
}

func TestResolveEpayQRScanLinkRefusesCodesThatCanNoLongerPay(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	topUp := insertEpayScanTopUp(t, "QR-SCAN-2", "https://gateway.example.com/pay/submit/2/")
	token, err := CreateEpayQRToken(topUp.TradeNo, 1, "alipay", 60)
	require.NoError(t, err)
	now := common.GetTimestamp()

	// A paid, cancelled or expired order must not take another payment.
	for _, status := range []string{common.TopUpStatusSuccess, common.TopUpStatusCancelled, common.TopUpStatusExpired} {
		require.NoError(t, DB.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", status).Error)
		_, err := ResolveEpayQRScanLink(token.Token, now)
		assert.ErrorIs(t, err, ErrEpayQRTopUpClosed)
	}
	require.NoError(t, DB.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusPending).Error)

	// An order that never stored a gateway link has nothing to send the payer to.
	require.NoError(t, DB.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("qr_code", "").Error)
	_, err = ResolveEpayQRScanLink(token.Token, now)
	assert.ErrorIs(t, err, ErrEpayQRTokenExpired)
	require.NoError(t, DB.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("qr_code", topUp.QRCode).Error)

	// Refreshing the desktop code kills the previous one; past its own deadline
	// the current one is dead too.
	replacement, err := CreateEpayQRToken(topUp.TradeNo, 1, "alipay", 60)
	require.NoError(t, err)
	_, err = ResolveEpayQRScanLink(token.Token, now)
	assert.ErrorIs(t, err, ErrEpayQRTokenRevoked)
	_, err = ResolveEpayQRScanLink(replacement.Token, replacement.ExpiresAt+1)
	assert.ErrorIs(t, err, ErrEpayQRTokenExpired)

	_, err = ResolveEpayQRScanLink("missing-token", now)
	assert.ErrorIs(t, err, ErrEpayQRTokenNotFound)
}

func enableEpayPayerBanForTest(t *testing.T, maxPayers int, windowDays int) {
	t.Helper()
	setting := operation_setting.GetPaymentSetting()
	previous := *setting
	t.Cleanup(func() { *setting = previous })
	setting.EpayPayerBanEnabled = true
	setting.EpayPayerBanMaxPayers = maxPayers
	setting.EpayPayerBanWindowDays = windowDays
	setting.EpayPayerBanChannels = []string{"wxpay", "alipay"}
	setting.EpayPayerBanMessage = ""
}

func TestEpayPayerBanCountsDistinctPayersAndSuspendsTheAccount(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	enableEpayPayerBanForTest(t, 3, 30)

	user := insertEpayGuardUser(t, 9001, common.UserStatusEnabled)

	recordPayers := func(buyers ...string) {
		t.Helper()
		for i, buyer := range buyers {
			require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
				return RecordEpayPayerAndMaybeBan(tx, user.Id, "wxpay", buyer, "TRADE-"+buyer)
			}))
			_ = i
		}
	}

	recordPayers("buyer-a", "buyer-b", "buyer-c")
	_, err := GetActiveEpayPayerBan(user.Id)
	assert.ErrorIs(t, err, ErrEpayPayerBanNotFound)

	// The same payer paying again is still one payer.
	recordPayers("buyer-a")
	_, err = GetActiveEpayPayerBan(user.Id)
	assert.ErrorIs(t, err, ErrEpayPayerBanNotFound)

	var payerCount int64
	require.NoError(t, DB.Model(&EpayPaymentPayer{}).Where("user_id = ?", user.Id).Count(&payerCount).Error)
	assert.EqualValues(t, 3, payerCount)

	recordPayers("buyer-d")

	var banned EpayPayerBan
	require.NoError(t, DB.Where("user_id = ? AND lifted_at = 0", user.Id).Take(&banned).Error)
	assert.Equal(t, "wxpay", banned.PaymentMethod)
	assert.Equal(t, 4, banned.PayerCount)

	var storedUser User
	require.NoError(t, DB.Where("id = ?", user.Id).Take(&storedUser).Error)
	assert.Equal(t, common.UserStatusDisabled, storedUser.Status)
}

func TestEpayPayerBanSeparatesChannelsAndIgnoresMissingBuyer(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	enableEpayPayerBanForTest(t, 3, 30)

	user := insertEpayGuardUser(t, 9002, common.UserStatusEnabled)
	pay := func(method string, buyer string) {
		t.Helper()
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			return RecordEpayPayerAndMaybeBan(tx, user.Id, method, buyer, "TRADE-"+buyer)
		}))
	}

	for _, buyer := range []string{"wx-1", "wx-2", "wx-3"} {
		pay("wxpay", buyer)
	}
	for _, buyer := range []string{"ali-1", "ali-2", "ali-3", "ali-4"} {
		pay("alipay", buyer)
	}
	// Without a buyer id the gateway payment is not counted at all.
	pay("alipay", "")
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return RecordEpayPayerAndMaybeBan(tx, user.Id, "alipay", "   ", "TRADE-blank")
	}))

	var active EpayPayerBan
	require.NoError(t, DB.Where("user_id = ? AND lifted_at = 0", user.Id).Take(&active).Error)
	assert.Equal(t, "alipay", active.PaymentMethod)
	assert.Equal(t, 4, active.PayerCount)
}

func TestLiftEpayPayerBanRestoresPreviousStatusAndResetsTheCount(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	enableEpayPayerBanForTest(t, 3, 30)

	user := insertEpayGuardUser(t, 9003, common.UserStatusEnabled)
	for _, buyer := range []string{"p1", "p2", "p3", "p4"} {
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			return RecordEpayPayerAndMaybeBan(tx, user.Id, "wxpay", buyer, "TRADE-"+buyer)
		}))
	}
	ban, err := GetActiveEpayPayerBan(user.Id)
	require.NoError(t, err)

	lifted, err := LiftEpayPayerBan(user.Id, 1, "appealed")
	require.NoError(t, err)
	assert.NotZero(t, lifted.LiftedAt)

	var storedUser User
	require.NoError(t, DB.Where("id = ?", user.Id).Take(&storedUser).Error)
	assert.Equal(t, common.UserStatusEnabled, storedUser.Status)
	assert.Equal(t, ban.Id, lifted.Id)

	_, err = GetActiveEpayPayerBan(user.Id)
	assert.ErrorIs(t, err, ErrEpayPayerBanNotFound)

	// Payers seen before the lift no longer count; four new ones ban again.
	for _, buyer := range []string{"p1", "p2", "p3"} {
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			return RecordEpayPayerAndMaybeBan(tx, user.Id, "wxpay", buyer, "TRADE-2-"+buyer)
		}))
	}
	_, err = GetActiveEpayPayerBan(user.Id)
	assert.ErrorIs(t, err, ErrEpayPayerBanNotFound)
}

func TestValidateAndFillSeparatesBannedFromWrongPassword(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	enableEpayPayerBanForTest(t, 3, 30)

	hash, err := common.Password2Hash("correct-password")
	require.NoError(t, err)
	user := &User{
		Id:       9100,
		Username: "epay_banned_login",
		AffCode:  "AFF9100",
		Password: hash,
		Status:   common.UserStatusDisabled,
	}
	require.NoError(t, DB.Create(user).Error)

	// A wrong password must not reveal that the account exists.
	wrong := &User{Username: user.Username, Password: "wrong-password"}
	assert.ErrorIs(t, wrong.ValidateAndFill(), ErrInvalidCredentials)

	// The right password reaches the ban branch.
	blocked := &User{Username: user.Username, Password: "correct-password"}
	assert.ErrorIs(t, blocked.ValidateAndFill(), ErrUserBanned)
}

func TestLiftEpayPayerBanWithoutActiveBanFails(t *testing.T) {
	cleanupEpayPaymentGuard(t)
	user := insertEpayGuardUser(t, 9004, common.UserStatusEnabled)
	_, err := LiftEpayPayerBan(user.Id, 1, "")
	assert.ErrorIs(t, err, ErrEpayPayerBanNotActive)
}

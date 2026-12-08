package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type TopUp struct {
	Id              int     `json:"id"`
	UserId          int     `json:"user_id" gorm:"index"`
	Amount          int64   `json:"amount"`
	Money           float64 `json:"money"`
	TradeNo         string  `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string  `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string  `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	QRCode          string  `json:"-" gorm:"column:qr_code;type:text"`
	CreateTime      int64   `json:"create_time" gorm:"index"`
	CompleteTime    int64   `json:"complete_time"`
	Status          string  `json:"status"`
	// BonusQuota is the promotional quota granted on top of the paid quota. It
	// is fixed when the order is created so later setting changes never alter a
	// pending order.
	BonusQuota int64 `json:"bonus_quota" gorm:"type:bigint;default:0"`
	// Fee is the Epay surcharge included in Money, fixed when the order is
	// created. It covers the gateway fee, so referral rewards exclude it.
	Fee float64 `json:"fee" gorm:"default:0"`
}

type AdminTopUp struct {
	TopUp
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
}

const (
	PaymentMethodStripe       = "stripe"
	PaymentMethodCreem        = "creem"
	PaymentMethodWaffo        = "waffo"
	PaymentMethodWaffoPancake = "waffo_pancake"
	PaymentMethodBalance      = "balance"
)

const EpayOrderLifetimeSeconds int64 = 15 * 60

func EpayOrderExpiresAt(createTime int64) int64 {
	return createTime + EpayOrderLifetimeSeconds
}

func epayOrderExpired(createTime, now int64) bool {
	return createTime <= 0 || now >= EpayOrderExpiresAt(createTime)
}

const (
	PaymentProviderEpay         = "epay"
	PaymentProviderStripe       = "stripe"
	PaymentProviderCreem        = "creem"
	PaymentProviderWaffo        = "waffo"
	PaymentProviderWaffoPancake = "waffo_pancake"
	PaymentProviderBalance      = "balance"
)

var (
	ErrPaymentMethodMismatch = errors.New("payment method mismatch")
	ErrTopUpNotFound         = errors.New("topup not found")
	ErrTopUpStatusInvalid    = errors.New("topup status invalid")
	ErrPendingEpayQROrder    = errors.New("已有待支付微信订单，请先取消后再创建")
	// The quota errors reach the web console, so they carry message keys.
	ErrInvalidTopUpQuota        error = common.NewMessage("Invalid top-up quota")
	ErrTopUpQuotaLimitExceeded  error = common.NewMessage("Top-up quota limit exceeded")
	ErrWalletQuotaLimitExceeded error = common.NewMessage("Wallet quota limit exceeded")
)

func (topUp *TopUp) Insert() error {
	var err error
	err = DB.Create(topUp).Error
	return err
}

// HasSuccessfulTopUp reports whether the user has ever completed a recharge.
// It intentionally has no time-window limit because after-sales access is a
// permanent entitlement once a payment has succeeded.
func HasSuccessfulTopUp(userId int) (bool, error) {
	if userId <= 0 {
		return false, nil
	}
	var topUp TopUp
	err := DB.Select("id").
		Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess).
		Take(&topUp).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

func topUpQuotaMaxCurrent(creditedQuota int) (int, error) {
	if creditedQuota <= 0 || creditedQuota > common.MaxWalletQuota {
		return 0, ErrInvalidTopUpQuota
	}
	return common.MaxWalletQuota - creditedQuota, nil
}

// ValidateTopUpQuotaCapacity performs the user-facing pre-payment check. The
// settlement path repeats the same invariant with an atomic conditional
// update, because the wallet balance can change after checkout creation.
func ValidateTopUpQuotaCapacity(userId int, creditedQuota int) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	var user User
	if err := DB.Select("quota").Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	if user.Quota > maxCurrentQuota {
		return ErrTopUpQuotaLimitExceeded
	}
	return nil
}

// withTopUpBonus adds the order's bonus quota to the paid quota. The sum is
// re-validated against the wallet ceiling so a bonus can never overflow it.
func withTopUpBonus(topUp *TopUp, paidQuota int) (int, error) {
	if topUp.BonusQuota < 0 {
		return 0, ErrInvalidTopUpQuota
	}
	if topUp.BonusQuota == 0 {
		return paidQuota, nil
	}
	total, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(int64(paidQuota)).Add(decimal.NewFromInt(topUp.BonusQuota)),
	)
	if err != nil || total <= 0 {
		return 0, ErrInvalidTopUpQuota
	}
	return total, nil
}

// topUpBonusLogSuffix notes the bonus share of a settled credit in the user's
// top-up log. Both quotas come from withTopUpBonus, so their difference is the
// validated bonus.
func topUpBonusLogPart(creditedQuota int, paidQuota int) *common.Message {
	if creditedQuota <= paidQuota {
		return nil
	}
	return common.NewMessage("Includes top-up bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(creditedQuota - paidQuota)})
}

// inviterTopUpRewardQuota converts an invited user's actual payment into the
// inviter's referral reward. Money is stored in the gateway's currency, so it
// is converted back to quota with that gateway's unit price; providers without
// a unit price fall back to the paid quota (which excludes promotional bonus).
// The Epay fee included in Money pays the gateway, not for quota, so it is
// left out of the actual payment.
func inviterTopUpRewardQuota(topUp *TopUp, paidQuota int, percent float64) int {
	if percent <= 0 || !common.IsValidInviterTopUpRewardPercent(percent) || paidQuota <= 0 {
		return 0
	}
	unitPrice := 0.0
	switch topUp.PaymentProvider {
	case PaymentProviderEpay:
		unitPrice = operation_setting.Price
	case PaymentProviderWaffo:
		unitPrice = setting.WaffoUnitPrice
	case PaymentProviderWaffoPancake:
		unitPrice = setting.WaffoPancakeUnitPrice
	}
	base := decimal.NewFromInt(int64(paidQuota))
	if unitPrice > 0 && !math.IsInf(unitPrice, 0) && topUp.Money > 0 && !math.IsInf(topUp.Money, 0) {
		paidMoney := decimal.NewFromFloat(topUp.Money)
		if topUp.Fee > 0 && !math.IsInf(topUp.Fee, 0) {
			paidMoney = paidMoney.Sub(decimal.NewFromFloat(topUp.Fee))
		}
		if paidMoney.Sign() <= 0 {
			return 0
		}
		base = paidMoney.
			Div(decimal.NewFromFloat(unitPrice)).
			Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	}
	reward, err := common.WalletQuotaFromDecimalStrict(
		base.Mul(decimal.NewFromFloat(percent)).Div(decimal.NewFromInt(100)).Truncate(0),
	)
	if err != nil || reward <= 0 {
		return 0
	}
	return reward
}

type inviterTopUpReward struct {
	inviterId int
	quota     int
}

// creditInviterTopUpReward adds the referral reward for a settled top-up to the
// inviter's pending referral balance. It runs in the settlement transaction, so
// an order rewards its inviter at most once. Users who did not register with an
// invitation code have no inviter and earn nothing for anyone.
func creditInviterTopUpReward(tx *gorm.DB, topUp *TopUp, paidQuota int) (inviterTopUpReward, error) {
	if common.InviterTopUpRewardPercent <= 0 || !operation_setting.IsPaymentComplianceConfirmed() {
		return inviterTopUpReward{}, nil
	}
	var payer User
	err := tx.Unscoped().Select("id", "inviter_id").Where("id = ?", topUp.UserId).Take(&payer).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return inviterTopUpReward{}, nil
	}
	if err != nil {
		return inviterTopUpReward{}, err
	}
	if payer.InviterId <= 0 || payer.InviterId == topUp.UserId {
		return inviterTopUpReward{}, nil
	}
	reward := inviterTopUpRewardQuota(topUp, paidQuota, common.InviterTopUpRewardPercent)
	if reward <= 0 {
		return inviterTopUpReward{}, nil
	}
	maxCurrent := common.MaxWalletQuota - reward
	result := tx.Model(&User{}).
		Where("id = ? AND aff_quota <= ? AND aff_history <= ?", payer.InviterId, maxCurrent, maxCurrent).
		Updates(map[string]any{
			"aff_quota":   gorm.Expr("aff_quota + ?", reward),
			"aff_history": gorm.Expr("aff_history + ?", reward),
		})
	if result.Error != nil {
		return inviterTopUpReward{}, result.Error
	}
	if result.RowsAffected == 0 {
		return inviterTopUpReward{}, nil
	}
	return inviterTopUpReward{inviterId: payer.InviterId, quota: reward}, nil
}

func (reward inviterTopUpReward) record(inviteeId int) {
	if reward.inviterId <= 0 || reward.quota <= 0 {
		return
	}
	RecordLog(reward.inviterId, LogTypeSystem, common.NewMessage("Top-up referral reward from invited user (ID: {{id}}): {{quota}}", map[string]any{"id": inviteeId, "quota": logger.FormatQuota(reward.quota)}))
}

// creditTopUpQuota credits a paid top-up order and records the wallet credit
// audit row against the order's trade number.
func creditTopUpQuota(tx *gorm.DB, topUp *TopUp, creditedQuota int, updates map[string]any, details ...QuotaCreditMeta) error {
	meta := QuotaCreditMeta{}
	if len(details) > 0 {
		meta = details[0]
	}
	meta.Source = "topup"
	meta.Reference = topUp.TradeNo
	return creditWalletQuota(tx, topUp.UserId, creditedQuota, updates, meta)
}

// creditWalletQuota atomically enforces the wallet ceiling while adding quota.
// Keeping the predicate and increment in one UPDATE prevents two
// concurrent callbacks from both passing a separate read/check. The audit row
// shares the transaction so a credit is recorded only when it is committed.
func creditWalletQuota(tx *gorm.DB, userId int, creditedQuota int, updates map[string]any, meta QuotaCreditMeta) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	updateFields := make(map[string]any, len(updates)+1)
	maps.Copy(updateFields, updates)
	updateFields["quota"] = gorm.Expr("quota + ?", creditedQuota)

	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", userId, maxCurrentQuota).
		Updates(updateFields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return RecordQuotaCredit(tx, QuotaCredit{
			UserId: userId, Delta: int64(creditedQuota), Source: meta.Source, Reference: meta.Reference,
			RequestId: meta.RequestId, OperatorId: meta.OperatorId, Ip: meta.Ip,
		})
	}

	var count int64
	if err := tx.Model(&User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrTopUpQuotaLimitExceeded
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

func GetTopUpById(id int) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("id = ?", id).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func GetTopUpByTradeNo(tradeNo string) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("trade_no = ?", tradeNo).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

// CreatePendingEpayQRTopUp reserves one pending WeChat Epay order per user.
// The user row lock serializes concurrent checkout requests before the pending
// order lookup and insert, including on deployments with multiple instances.
func CreatePendingEpayQRTopUp(topUp *TopUp) error {
	if topUp == nil || topUp.UserId <= 0 {
		return errors.New("invalid topup")
	}
	if topUp.PaymentProvider != PaymentProviderEpay ||
		!operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) {
		return ErrPaymentMethodMismatch
	}

	return withWalletTransaction(topUp.UserId, func(tx *gorm.DB) error {
		// The frequency limit is checked first: when it applies, cancelling
		// the pending order would not help the user, since cancelled orders
		// still count.
		if err := rejectLimitedEpayOrder(tx, topUp); err != nil {
			return err
		}
		var pendingOrders []TopUp
		err := lockForUpdate(tx).
			Where("user_id = ? AND payment_provider = ? AND payment_method IN ? AND status = ?",
				topUp.UserId, PaymentProviderEpay, operation_setting.RestrictedEpayPaymentMethods, common.TopUpStatusPending).
			Find(&pendingOrders).Error
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		activeOrderFound := false
		for i := range pendingOrders {
			if epayOrderExpired(pendingOrders[i].CreateTime, now) {
				pendingOrders[i].Status = common.TopUpStatusExpired
				if err := tx.Save(&pendingOrders[i]).Error; err != nil {
					return err
				}
				continue
			}
			activeOrderFound = true
		}
		if activeOrderFound {
			return ErrPendingEpayQROrder
		}
		return tx.Create(topUp).Error
	})
}

// GetPendingEpayQRTopUp returns the user's active WeChat Epay order. Orders
// older than the checkout lifetime are expired while holding the wallet lock,
// so an abandoned order cannot block a later checkout.
func GetPendingEpayQRTopUp(userId int) (*TopUp, error) {
	if userId <= 0 {
		return nil, ErrTopUpNotFound
	}

	var pending *TopUp
	err := withWalletTransaction(userId, func(tx *gorm.DB) error {
		var orders []TopUp
		if err := lockForUpdate(tx).
			Where("user_id = ? AND payment_provider = ? AND payment_method IN ? AND status = ?",
				userId, PaymentProviderEpay, operation_setting.RestrictedEpayPaymentMethods, common.TopUpStatusPending).
			Order("create_time DESC").Find(&orders).Error; err != nil {
			return err
		}
		now := time.Now().Unix()
		for i := range orders {
			if epayOrderExpired(orders[i].CreateTime, now) {
				orders[i].Status = common.TopUpStatusExpired
				if err := tx.Save(&orders[i]).Error; err != nil {
					return err
				}
				continue
			}
			if pending == nil {
				copy := orders[i]
				pending = &copy
			}
		}
		return nil
	})
	return pending, err
}

// ExpirePendingEpayQRTopUp marks an overdue order expired while holding
// the user wallet lock. It leaves a completed or cancelled order untouched.
func ExpirePendingEpayQRTopUp(userId int, tradeNo string) error {
	return withWalletTransaction(userId, func(tx *gorm.DB) error {
		var topUp TopUp
		if err := lockForUpdate(tx).
			Where("user_id = ? AND trade_no = ?", userId, tradeNo).
			First(&topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if topUp.PaymentProvider != PaymentProviderEpay ||
			!operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending ||
			!epayOrderExpired(topUp.CreateTime, time.Now().Unix()) {
			return nil
		}
		topUp.Status = common.TopUpStatusExpired
		if err := tx.Save(&topUp).Error; err != nil {
			return err
		}
		return closeEpayQRTokensTx(tx, tradeNo, EpayQRTokenStatusRevoked)
	})
}

const epayOrderExpiryBatchSize = 500

// ExpireOverdueEpayTopUps marks every Epay order (any payment method) that is
// still pending past its checkout lifetime as expired. The conditional UPDATE
// never touches an order a concurrent callback has already completed, and
// RechargeEpay still settles an expired order when a verified late callback
// arrives.
func ExpireOverdueEpayTopUps(now int64) (int64, error) {
	// Select candidate ids with a plain read first so the UPDATE only locks
	// rows by primary key; an unindexed UPDATE would lock every scanned row
	// on MySQL and could block concurrent checkouts.
	var ids []int
	if err := DB.Model(&TopUp{}).
		Where("payment_provider = ? AND status = ? AND create_time <= ?",
			PaymentProviderEpay, common.TopUpStatusPending, now-EpayOrderLifetimeSeconds).
		Limit(epayOrderExpiryBatchSize).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := DB.Model(&TopUp{}).
		Where("id IN ? AND status = ?", ids, common.TopUpStatusPending).
		Update("status", common.TopUpStatusExpired)
	if result.Error != nil {
		return result.RowsAffected, result.Error
	}
	// A closed order must not leave a working QR entry behind.
	var trades []string
	if err := DB.Model(&TopUp{}).Where("id IN ?", ids).Pluck("trade_no", &trades).Error; err == nil && len(trades) > 0 {
		if err := DB.Model(&EpayQRToken{}).Where("trade_no IN ?", trades).
			Where("status IN ?", []string{EpayQRTokenStatusActive, EpayQRTokenStatusConsumed,
				EpayQRTokenStatusPendingConfirm, EpayQRTokenStatusConfirmed}).
			Update("status", EpayQRTokenStatusRevoked).Error; err != nil {
			common.SysError(common.LogText("epay qr token revoke failed: %s", err.Error()))
		}
	}
	return result.RowsAffected, nil
}

// ListEpayTopUpsAwaitingGateway returns unsettled Epay top-ups created in
// [createdFrom, createdTo] that RechargeEpay would still accept: pending and
// expired orders of any method, and cancelled WeChat orders. Newest first.
func ListEpayTopUpsAwaitingGateway(createdFrom int64, createdTo int64, limit int) ([]TopUp, error) {
	var topUps []TopUp
	err := DB.Select("id", "trade_no", "payment_method", "money", "status", "create_time").
		Where("payment_provider = ? AND create_time >= ? AND create_time <= ?", PaymentProviderEpay, createdFrom, createdTo).
		Where(DB.Where("status IN ?", []string{common.TopUpStatusPending, common.TopUpStatusExpired}).
			Or("status = ? AND payment_method IN ?", common.TopUpStatusCancelled, operation_setting.RestrictedEpayPaymentMethods)).
		Order("id DESC").
		Limit(limit).
		Find(&topUps).Error
	return topUps, err
}

// UpdateEpayQRCode stores the QR payload without overwriting a payment
// status that may have changed while the gateway request was in flight.
func UpdateEpayQRCode(tradeNo, qrCode string) error {
	if tradeNo == "" || qrCode == "" {
		return errors.New("未提供二维码信息")
	}
	return DB.Model(&TopUp{}).
		Where("trade_no = ? AND payment_provider = ? AND payment_method IN ? AND status = ?",
			tradeNo, PaymentProviderEpay, operation_setting.RestrictedEpayPaymentMethods, common.TopUpStatusPending).
		Update("qr_code", qrCode).Error
}

// CancelPendingEpayQRTopUp cancels an owned pending WeChat Epay order.
// Repeating cancellation for an already cancelled/expired/failed order is idempotent;
// successful orders are never changed by this operation.
func CancelPendingEpayQRTopUp(userId int, tradeNo string) error {
	if userId <= 0 || tradeNo == "" {
		return ErrTopUpNotFound
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	return withWalletTransaction(userId, func(tx *gorm.DB) error {
		var topUp TopUp
		if err := lockForUpdate(tx).
			Where("user_id = ? AND "+refCol+" = ?", userId, tradeNo).
			First(&topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if topUp.PaymentProvider != PaymentProviderEpay ||
			!operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) {
			return ErrPaymentMethodMismatch
		}
		switch topUp.Status {
		case common.TopUpStatusPending:
			topUp.Status = common.TopUpStatusCancelled
			if err := tx.Save(&topUp).Error; err != nil {
				return err
			}
			return closeEpayQRTokensTx(tx, tradeNo, EpayQRTokenStatusRevoked)
		case common.TopUpStatusExpired, common.TopUpStatusCancelled, common.TopUpStatusFailed:
			return nil
		default:
			return ErrTopUpStatusInvalid
		}
	})
}

func UpdatePendingTopUpStatus(tradeNo string, expectedPaymentProvider string, targetStatus string) error {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}

		topUp.Status = targetStatus
		return tx.Save(topUp).Error
	})
}

// RechargeEpay 原子完成易支付订单：订单行锁、状态校验、成功更新与用户额度增加
// 在同一个事务内完成，因此同一订单的并发/重复回调（包括多实例部署下）最多充值一次。
// alreadyDone=true 表示订单此前已完成，本次为幂等重复回调。
// 进程内的 LockOrder 只是优化，正确性由本函数的数据库行锁保证。
// Orders retain their own status lock and idempotency check inside the wallet
// transaction. The owner lookup is only used to acquire locks in user-first order.
func withTopUpWalletTransaction(tradeNo string, work func(*gorm.DB) error) error {
	var order TopUp
	if err := DB.Select("user_id").Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
		return ErrTopUpNotFound
	}
	return withWalletTransaction(order.UserId, work)
}

func RechargeEpay(tradeNo string, actualPaymentMethod string, callerIp string, buyer string) (alreadyDone bool, err error) {
	if tradeNo == "" {
		return false, errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var quotaToAdd int
	var bonusNote *common.Message
	var inviterReward inviterTopUpReward
	topUp := &TopUp{}
	err = withTopUpWalletTransaction(tradeNo, func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if topUp.PaymentProvider != PaymentProviderEpay {
			return ErrPaymentMethodMismatch
		}
		if operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) &&
			actualPaymentMethod != topUp.PaymentMethod {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status == common.TopUpStatusSuccess {
			alreadyDone = true
			return nil
		}
		// A user can cancel the QR dialog, or the order can expire, at the same
		// moment that the gateway completes the payment. Keep accepting a
		// verified success for an expired order (any method) and a cancelled
		// wxpay order so that a late callback cannot strand funds already
		// collected by the gateway.
		if topUp.Status != common.TopUpStatusPending &&
			topUp.Status != common.TopUpStatusExpired &&
			!(topUp.Status == common.TopUpStatusCancelled &&
				operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) &&
				actualPaymentMethod == topUp.PaymentMethod) {
			return ErrTopUpStatusInvalid
		}
		if actualPaymentMethod != "" && topUp.PaymentMethod != actualPaymentMethod {
			topUp.PaymentMethod = actualPaymentMethod
		}
		paidQuota, quotaErr := common.WalletQuotaFromDecimalStrict(
			decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
		)
		if quotaErr != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quotaToAdd, quotaErr = withTopUpBonus(topUp, paidQuota); quotaErr != nil {
			return quotaErr
		}
		bonusNote = topUpBonusLogPart(quotaToAdd, paidQuota)
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}
		if err := creditTopUpQuota(tx, topUp, quotaToAdd, nil, QuotaCreditMeta{Ip: callerIp}); err != nil {
			return err
		}
		// The payer guard runs after the credit so a suspension never blocks a
		// payment the gateway already collected.
		if err := RecordEpayPayerAndMaybeBan(tx, topUp.UserId, topUp.PaymentMethod, buyer, tradeNo); err != nil {
			return err
		}
		if err := closeEpayQRTokensTx(tx, tradeNo, EpayQRTokenStatusExpired); err != nil {
			return err
		}
		var rewardErr error
		inviterReward, rewardErr = creditInviterTopUpReward(tx, topUp, paidQuota)
		return rewardErr
	})
	if err != nil {
		if !errors.Is(err, ErrTopUpNotFound) && !errors.Is(err, ErrPaymentMethodMismatch) && !errors.Is(err, ErrTopUpStatusInvalid) {
			common.SysError(common.LogText("epay topup failed: %s", err.Error()))
		}
		return false, err
	}
	if alreadyDone {
		return true, nil
	}

	common.SysLog(fmt.Sprintf("易支付充值成功 trade_no=%s user_id=%d quota_to_add=%d money=%.2f", topUp.TradeNo, topUp.UserId, quotaToAdd, topUp.Money))
	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentProviderEpay, bonusNote)
	inviterReward.record(topUp.UserId)
	return false, nil
}

// Recharge credits a completed Stripe checkout. paidAmount and paidCurrency
// are what Stripe charged; TopUp.Money is the quota base, not the charge.
// An empty paidAmount logs the payment as unknown.
func Recharge(referenceId string, customerId string, callerIp string, paidAmount string, paidCurrency string) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	var bonusNote *common.Message
	var inviterReward inviterTopUpReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = withTopUpWalletTransaction(referenceId, func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderStripe {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		paidQuota, err := common.WalletQuotaFromDecimalStrict(
			decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
		)
		if err != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quota, err = withTopUpBonus(topUp, paidQuota); err != nil {
			return err
		}
		bonusNote = topUpBonusLogPart(quota, paidQuota)
		if err := creditTopUpQuota(tx, topUp, quota, map[string]any{
			"stripe_customer": customerId,
		}, QuotaCreditMeta{Ip: callerIp}); err != nil {
			return err
		}
		inviterReward, err = creditInviterTopUpReward(tx, topUp, paidQuota)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}

	paid := map[string]any{"quota": logger.FormatQuota(quota), "amount": "-"}
	if paidAmount != "" {
		paid["amount"] = paidAmount
		paid["currency"] = paidCurrency
	}
	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", paid), callerIp, topUp.PaymentMethod, PaymentMethodStripe, bonusNote)
	inviterReward.record(topUp.UserId)

	return nil
}

// topUpQueryWindowSeconds 限制充值记录查询的时间窗口（秒）。
const topUpQueryWindowSeconds int64 = 30 * 24 * 60 * 60

// topUpQueryCutoff 返回允许查询的最早 create_time（秒级 Unix 时间戳）。
func topUpQueryCutoff() int64 {
	return common.GetTimestamp() - topUpQueryWindowSeconds
}

func GetUserTopUps(userId int, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	cutoff := topUpQueryCutoff()

	// Get total count within transaction
	err = tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, cutoff).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated topups within same transaction
	err = tx.Where("user_id = ? AND create_time >= ?", userId, cutoff).Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// GetAllTopUps 获取全平台的充值记录（管理员使用，不限制时间窗口）
func GetAllTopUps(pageInfo *common.PageInfo) (topups []*AdminTopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	if err = tx.Model(&TopUp{}).Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	var records []*TopUp
	if err = tx.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&records).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	topups, err = attachAdminTopUpUsers(tx, records)
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// searchTopUpCountHardLimit 搜索充值记录时 COUNT 的安全上限，
// 防止对超大表执行无界 COUNT 触发 DoS。
const searchTopUpCountHardLimit = 10000

// SearchUserTopUps 按订单号搜索某用户的充值记录
func SearchUserTopUps(userId int, keyword string, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, topUpQueryCutoff())
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to count search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// SearchAllTopUps 按订单号、用户 ID 和支付方式搜索全平台充值记录（管理员使用，不限制时间窗口）。
func SearchAllTopUps(filter TopUpFilter, pageInfo *common.PageInfo) (topups []*AdminTopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query, err := filter.apply(tx.Model(&TopUp{}))
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to count search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	var records []*TopUp
	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&records).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}
	topups, err = attachAdminTopUpUsers(tx, records)
	if err != nil {
		tx.Rollback()
		common.SysError("failed to load topup users: " + err.Error())
		return nil, 0, errors.New("搜索充值记录失败")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// TopUpFilter selects top-up orders for the admin order list and export. Zero
// fields do not filter; the timestamps bound the order creation time.
type TopUpFilter struct {
	Keyword        string
	UserId         int
	PaymentMethod  string
	TxHash         string
	StartTimestamp int64
	EndTimestamp   int64
}

func (filter TopUpFilter) apply(query *gorm.DB) (*gorm.DB, error) {
	if filter.UserId != 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Keyword != "" {
		pattern, err := sanitizeLikePattern(filter.Keyword)
		if err != nil {
			return nil, err
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}
	if filter.TxHash != "" {
		// USDT trade_no format: USDT-{chain}-{txhash_without_0x}-{logIndex}.
		// Strip the 0x prefix so both "0xabc" and "abc" match the same row.
		hash := strings.ToLower(strings.TrimPrefix(filter.TxHash, "0x"))
		pattern, err := sanitizeLikePattern(hash)
		if err != nil {
			return nil, err
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", "%"+pattern+"%")
	}
	if filter.PaymentMethod != "" {
		query = query.Where("payment_method = ?", filter.PaymentMethod)
	}
	if filter.StartTimestamp != 0 {
		query = query.Where("create_time >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp != 0 {
		query = query.Where("create_time <= ?", filter.EndTimestamp)
	}
	return query, nil
}

const topUpExportBatchSize = 500

// StreamAllTopUps calls fn with each top-up order matching filter, newest
// first, with its user. Orders are read in batches by id, so an export never
// holds the whole result in memory or keeps one query open.
func StreamAllTopUps(ctx context.Context, filter TopUpFilter, fn func(*AdminTopUp) error) error {
	db := DB.WithContext(ctx)
	query, err := filter.apply(db.Model(&TopUp{}))
	if err != nil {
		return err
	}
	query = query.Session(&gorm.Session{})

	lastId := 0
	for {
		batch := query
		if lastId != 0 {
			batch = batch.Where("id < ?", lastId)
		}
		var records []*TopUp
		if err := batch.Order("id desc").Limit(topUpExportBatchSize).Find(&records).Error; err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		topups, err := attachAdminTopUpUsers(db, records)
		if err != nil {
			return err
		}
		for _, topUp := range topups {
			if err := fn(topUp); err != nil {
				return err
			}
		}
		if len(records) < topUpExportBatchSize {
			return nil
		}
		lastId = records[len(records)-1].Id
	}
}

func attachAdminTopUpUsers(tx *gorm.DB, topups []*TopUp) ([]*AdminTopUp, error) {
	userIds := make([]int, 0, len(topups))
	for _, topUp := range topups {
		userIds = append(userIds, topUp.UserId)
	}

	usersById := make(map[int]User, len(userIds))
	if len(userIds) > 0 {
		var users []User
		if err := tx.Unscoped().Select("id", "username", "display_name", "email").Where("id IN ?", userIds).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, user := range users {
			usersById[user.Id] = user
		}
	}

	result := make([]*AdminTopUp, 0, len(topups))
	for _, topUp := range topups {
		user := usersById[topUp.UserId]
		result = append(result, &AdminTopUp{
			TopUp:       *topUp,
			Username:    user.Username,
			DisplayName: user.DisplayName,
			Email:       user.Email,
		})
	}
	return result, nil
}

// ManualCompleteTopUp 管理员手动完成订单并给用户充值
func ManualCompleteTopUp(tradeNo string, callerIp string, details ...QuotaCreditMeta) error {
	if tradeNo == "" {
		return common.NewMessage("Order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var userId int
	var quotaToAdd int
	var bonusNote *common.Message
	var payMoney float64
	var paymentMethod string
	var inviterReward inviterTopUpReward

	err := withTopUpWalletTransaction(tradeNo, func(tx *gorm.DB) error {
		topUp := &TopUp{}
		// 行级锁，避免并发补单
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return common.NewMessage("Top-up order does not exist")
		}

		// 幂等处理：已成功直接返回
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		// Overdue Epay orders are expired automatically, but the gateway may
		// still have collected the payment, so admins can complete them too.
		if topUp.Status != common.TopUpStatusPending &&
			!(topUp.Status == common.TopUpStatusExpired && topUp.PaymentProvider == PaymentProviderEpay) {
			return common.NewMessage("Order is not pending payment and cannot be completed")
		}

		// 计算应充值额度：
		// - Stripe 订单：Money 代表经分组倍率换算后的美元数量，直接 * QuotaPerUnit
		// - 其他订单（如易支付）：Amount 为美元数量，* QuotaPerUnit
		var paidQuota int
		var quotaErr error
		if topUp.PaymentProvider == PaymentProviderStripe {
			paidQuota, quotaErr = common.WalletQuotaFromDecimalStrict(
				decimal.NewFromFloat(topUp.Money).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
			)
		} else {
			paidQuota, quotaErr = common.WalletQuotaFromDecimalStrict(
				decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
			)
		}
		if quotaErr != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quotaToAdd, quotaErr = withTopUpBonus(topUp, paidQuota); quotaErr != nil {
			return quotaErr
		}
		bonusNote = topUpBonusLogPart(quotaToAdd, paidQuota)

		// 标记完成
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		// 增加用户额度（立即写库，保持一致性）
		if err := creditTopUpQuota(tx, topUp, quotaToAdd, nil, details...); err != nil {
			return err
		}
		if inviterReward, quotaErr = creditInviterTopUpReward(tx, topUp, paidQuota); quotaErr != nil {
			return quotaErr
		}

		userId = topUp.UserId
		payMoney = topUp.Money
		paymentMethod = topUp.PaymentMethod
		return nil
	})

	if err != nil {
		return err
	}
	if quotaToAdd == 0 {
		return nil
	}

	// 事务外记录日志，避免阻塞
	RecordTopupLog(userId, common.NewMessage("Administrator completed the order, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", payMoney)}), callerIp, paymentMethod, "admin", bonusNote)
	inviterReward.record(userId)
	return nil
}
func RechargeCreem(referenceId string, customerEmail string, customerName string, callerIp string) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	var inviterReward inviterTopUpReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = withTopUpWalletTransaction(referenceId, func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderCreem {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		// Creem 直接使用 Amount 作为充值额度（整数）
		paidQuota, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(topUp.Amount))
		if err != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quota, err = withTopUpBonus(topUp, paidQuota); err != nil {
			return err
		}

		// 构建更新字段，优先使用邮箱，如果邮箱为空则使用用户名
		updateFields := map[string]any{}

		// 如果有客户邮箱，尝试更新用户邮箱（仅当用户邮箱为空时）
		if customerEmail != "" {
			// 先检查用户当前邮箱是否为空
			var user User
			err = tx.Where("id = ?", topUp.UserId).First(&user).Error
			if err != nil {
				return err
			}

			// 如果用户邮箱为空，则更新为支付时使用的邮箱
			if user.Email == "" {
				updateFields["email"] = customerEmail
			}
		}

		if err := creditTopUpQuota(tx, topUp, quota, updateFields, QuotaCreditMeta{Ip: callerIp}); err != nil {
			return err
		}
		inviterReward, err = creditInviterTopUpReward(tx, topUp, paidQuota)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("creem topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}

	RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Creem", "quota": quota, "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodCreem)
	inviterReward.record(topUp.UserId)

	return nil
}

func RechargeWaffo(tradeNo string, callerIp string) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	var bonusNote *common.Message
	var inviterReward inviterTopUpReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = withTopUpWalletTransaction(tradeNo, func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffo {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil // 幂等：已成功直接返回
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		paidQuota, err := common.WalletQuotaFromDecimalStrict(
			decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
		)
		if err != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quotaToAdd, err = withTopUpBonus(topUp, paidQuota); err != nil {
			return err
		}
		bonusNote = topUpBonusLogPart(quotaToAdd, paidQuota)

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := creditTopUpQuota(tx, topUp, quotaToAdd, nil, QuotaCreditMeta{Ip: callerIp}); err != nil {
			return err
		}
		inviterReward, err = creditInviterTopUpReward(tx, topUp, paidQuota)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("waffo topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}

	if quotaToAdd > 0 {
		RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodWaffo, bonusNote)
	}
	inviterReward.record(topUp.UserId)

	return nil
}

func RechargeWaffoPancake(tradeNo string) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	var bonusNote *common.Message
	var inviterReward inviterTopUpReward
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = withTopUpWalletTransaction(tradeNo, func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffoPancake {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		paidQuota, err := common.WalletQuotaFromDecimalStrict(
			decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
		)
		if err != nil || paidQuota <= 0 {
			return ErrInvalidTopUpQuota
		}
		if quotaToAdd, err = withTopUpBonus(topUp, paidQuota); err != nil {
			return err
		}
		bonusNote = topUpBonusLogPart(quotaToAdd, paidQuota)

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := creditTopUpQuota(tx, topUp, quotaToAdd, nil); err != nil {
			return err
		}
		inviterReward, err = creditInviterTopUpReward(tx, topUp, paidQuota)
		return err
	})

	if err != nil {
		common.SysError(common.LogText("waffo pancake topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}

	if quotaToAdd > 0 {
		RecordLog(topUp.UserId, LogTypeTopup, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo Pancake", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}), bonusNote)
	}
	inviterReward.record(topUp.UserId)

	return nil
}

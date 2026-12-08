package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"gorm.io/gorm"
)

// Epay payer guard: one account should be funded by its owner. When WeChat or
// Alipay payments for one account come from more distinct payer accounts than
// the configured limit inside the window, the account is suspended until an
// administrator lifts the ban.
const (
	EpayPayerBanReasonTooManyPayers = "too_many_payers"

	MaxEpayPayerBanNoteLength = 200
)

var (
	ErrEpayPayerBanned        = errors.New("epay payer ban active")
	ErrEpayPayerBanNotFound   = errors.New("epay payer ban not found")
	ErrEpayPayerBanNotActive  = errors.New("epay payer ban not active")
	ErrEpayPayerBuyerRequired = errors.New("epay payer buyer required")
)

// EpayPaymentPayer is one distinct payer account that funded a user's order.
// Only sha256(buyer) is stored: it distinguishes payers without keeping the
// third-party account id in clear text.
type EpayPaymentPayer struct {
	Id            int    `json:"id"`
	UserId        int    `json:"user_id" gorm:"uniqueIndex:idx_epp_user_method_buyer,priority:1"`
	PaymentMethod string `json:"payment_method" gorm:"type:varchar(50);uniqueIndex:idx_epp_user_method_buyer,priority:2"`
	BuyerKey      string `json:"buyer_key" gorm:"type:varchar(64);uniqueIndex:idx_epp_user_method_buyer,priority:3"`
	FirstPaidAt   int64  `json:"first_paid_at" gorm:"index:idx_epp_first_paid"`
	LastPaidAt    int64  `json:"last_paid_at"`
	PaidCount     int    `json:"paid_count"`
	TradeNo       string `json:"trade_no" gorm:"type:varchar(255)"`
}

// EpayPayerBan records one suspension. LiftedAt == 0 means it is active.
// PreviousStatus restores exactly what the account was before the ban, so
// lifting it never re-enables an account an administrator disabled for another
// reason.
type EpayPayerBan struct {
	Id             int    `json:"id"`
	UserId         int    `json:"user_id" gorm:"index:idx_epb_user_time,priority:1"`
	BannedAt       int64  `json:"banned_at" gorm:"index:idx_epb_user_time,priority:2"`
	LiftedAt       int64  `json:"lifted_at"`
	OperatorId     int    `json:"operator_id"`
	Note           string `json:"note" gorm:"type:varchar(255)"`
	PaymentMethod  string `json:"payment_method" gorm:"type:varchar(50)"`
	PayerCount     int    `json:"payer_count"`
	PreviousStatus int    `json:"previous_status"`
	Reason         string `json:"reason" gorm:"type:varchar(50)"`
}

// HashEpayBuyer returns the stored key for a gateway buyer id.
func HashEpayBuyer(buyer string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(buyer)))
	return hex.EncodeToString(sum[:])
}

// epayPayerBanBaseline is the timestamp before which payments no longer count:
// the latest lift for the user, or 0 when the user was never banned.
func epayPayerBanBaseline(tx *gorm.DB, userId int) (int64, error) {
	var ban EpayPayerBan
	err := tx.Select("lifted_at").Where("user_id = ? AND lifted_at > 0", userId).
		Order("lifted_at DESC").Limit(1).Find(&ban).Error
	return ban.LiftedAt, err
}

// countEpayPayers counts distinct payer accounts for the user on one channel
// inside the window and after the latest lift.
func countEpayPayers(tx *gorm.DB, userId int, paymentMethod string, windowSeconds int64, baseline int64, now int64) (int64, error) {
	query := tx.Model(&EpayPaymentPayer{}).
		Where("user_id = ? AND payment_method = ?", userId, paymentMethod)
	if windowSeconds > 0 {
		query = query.Where("first_paid_at >= ?", now-windowSeconds)
	}
	if baseline > 0 {
		query = query.Where("first_paid_at > ?", baseline)
	}
	var count int64
	err := query.Count(&count).Error
	return count, err
}

// recordEpayPayer stores or refreshes one payer account for the user. The caller
// holds the user row lock inside the wallet transaction, so the read-then-write
// upsert cannot race with another payment of the same user.
func recordEpayPayer(tx *gorm.DB, userId int, paymentMethod string, buyer string, tradeNo string, now int64) error {
	buyer = strings.TrimSpace(buyer)
	if buyer == "" {
		return ErrEpayPayerBuyerRequired
	}
	key := HashEpayBuyer(buyer)
	var payer EpayPaymentPayer
	err := tx.Where("user_id = ? AND payment_method = ? AND buyer_key = ?", userId, paymentMethod, key).
		Take(&payer).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&EpayPaymentPayer{
			UserId:        userId,
			PaymentMethod: paymentMethod,
			BuyerKey:      key,
			FirstPaidAt:   now,
			LastPaidAt:    now,
			PaidCount:     1,
			TradeNo:       tradeNo,
		}).Error
	}
	if err != nil {
		return err
	}
	return tx.Model(&EpayPaymentPayer{}).Where("id = ?", payer.Id).Updates(map[string]any{
		"last_paid_at": now,
		"paid_count":   gorm.Expr("paid_count + 1"),
		"trade_no":     tradeNo,
	}).Error
}

// RecordEpayPayerAndMaybeBan records the payer of a successful WeChat/Alipay
// payment and suspends the account once it exceeds the configured number of
// distinct payers. It runs inside RechargeEpay's wallet transaction.
func RecordEpayPayerAndMaybeBan(tx *gorm.DB, userId int, paymentMethod string, buyer string, tradeNo string) error {
	ban := operation_setting.GetEpayPayerBan()
	if !ban.Enabled || !ban.AppliesToPaymentMethod(paymentMethod) {
		return nil
	}
	buyer = strings.TrimSpace(buyer)
	if buyer == "" {
		// The gateway did not report the payer account; skip the count rather
		// than suspend on evidence we do not have.
		return nil
	}
	now := common.GetTimestamp()
	if err := recordEpayPayer(tx, userId, paymentMethod, buyer, tradeNo, now); err != nil {
		return err
	}
	baseline, err := epayPayerBanBaseline(tx, userId)
	if err != nil {
		return err
	}
	count, err := countEpayPayers(tx, userId, paymentMethod, ban.WindowSeconds, baseline, now)
	if err != nil {
		return err
	}
	if count <= int64(ban.MaxPayers) {
		return nil
	}
	return suspendUserForEpayPayers(tx, userId, paymentMethod, int(count), now)
}

func suspendUserForEpayPayers(tx *gorm.DB, userId int, paymentMethod string, payerCount int, now int64) error {
	var active EpayPayerBan
	err := tx.Where("user_id = ? AND lifted_at = 0", userId).Take(&active).Error
	if err == nil {
		// Already suspended; record nothing further.
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var user User
	if err := lockForUpdate(tx).Select("id", "status").Where("id = ?", userId).Take(&user).Error; err != nil {
		return err
	}
	if err := tx.Create(&EpayPayerBan{
		UserId:         userId,
		BannedAt:       now,
		PaymentMethod:  paymentMethod,
		PayerCount:     payerCount,
		PreviousStatus: user.Status,
		Reason:         EpayPayerBanReasonTooManyPayers,
	}).Error; err != nil {
		return err
	}
	if user.Status == common.UserStatusDisabled {
		return nil
	}
	return tx.Model(&User{}).Where("id = ?", userId).Update("status", common.UserStatusDisabled).Error
}

// GetActiveEpayPayerBan returns the user's active suspension, or
// ErrEpayPayerBanNotFound.
func GetActiveEpayPayerBan(userId int) (*EpayPayerBan, error) {
	var ban EpayPayerBan
	err := DB.Where("user_id = ? AND lifted_at = 0", userId).Order("banned_at DESC").Take(&ban).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrEpayPayerBanNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ban, nil
}

// EpayPayerBanMessage is the text shown at login. An administrator message wins;
// otherwise the caller's translated default key is used with a reason.
func EpayPayerBanMessage(ban *EpayPayerBan) *common.Message {
	configured := strings.TrimSpace(operation_setting.GetPaymentSetting().EpayPayerBanMessage)
	if configured != "" {
		return common.NewMessage(configured)
	}
	return common.NewMessage("Your account has been suspended: paid by too many different payers", map[string]any{
		"payer_count": ban.PayerCount,
	})
}

// LiftEpayPayerBan ends a suspension and restores the account status that was
// in effect before the ban.
func LiftEpayPayerBan(userId int, operatorId int, note string) (*EpayPayerBan, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxEpayPayerBanNoteLength {
		return nil, common.NewMessage("Note cannot exceed {{max}} characters", map[string]any{"max": MaxEpayPayerBanNoteLength})
	}
	var lifted *EpayPayerBan
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockUserRow(tx, userId); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("User does not exist")
			}
			return err
		}
		var ban EpayPayerBan
		err := tx.Where("user_id = ? AND lifted_at = 0", userId).Order("banned_at DESC").Take(&ban).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrEpayPayerBanNotActive
		}
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(&EpayPayerBan{}).Where("id = ?", ban.Id).Updates(map[string]any{
			"lifted_at":   now,
			"operator_id": operatorId,
			"note":        note,
		}).Error; err != nil {
			return err
		}
		ban.LiftedAt = now
		ban.OperatorId = operatorId
		ban.Note = note
		lifted = &ban
		status := ban.PreviousStatus
		if status == 0 {
			status = common.UserStatusEnabled
		}
		return tx.Model(&User{}).Where("id = ?", userId).Update("status", status).Error
	})
	if err != nil {
		return nil, err
	}
	return lifted, nil
}

// EpayPayerBannedUser is one row of the administrator's banned-user list.
type EpayPayerBannedUser struct {
	UserId         int    `json:"user_id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
	BannedAt       int64  `json:"banned_at"`
	PaymentMethod  string `json:"payment_method"`
	PayerCount     int    `json:"payer_count"`
	LastPaidAt     int64  `json:"last_paid_at"`
	PreviousStatus int    `json:"previous_status"`
}

// ListEpayPayerBannedUsers returns users with an active payer suspension,
// newest first.
func ListEpayPayerBannedUsers(keyword string, pageInfo *common.PageInfo) ([]EpayPayerBannedUser, int64, error) {
	items := []EpayPayerBannedUser{}
	query := DB.Model(&EpayPayerBan{}).Where("lifted_at = 0")
	keyword = strings.TrimSpace(keyword)
	if keyword != "" {
		pattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		pattern = "%" + pattern + "%"
		users := DB.Unscoped().Model(&User{}).Select("id")
		if id, convErr := strconv.Atoi(keyword); convErr == nil {
			users = users.Where("id = ? OR username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'", id, pattern, pattern)
		} else {
			users = users.Where("username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'", pattern, pattern)
		}
		query = query.Where("user_id IN (?)", users)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var bans []EpayPayerBan
	if err := query.Order("banned_at DESC").Order("id DESC").
		Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).
		Find(&bans).Error; err != nil {
		return nil, 0, err
	}
	if len(bans) == 0 {
		return items, total, nil
	}
	userIds := make([]int, 0, len(bans))
	for _, ban := range bans {
		userIds = append(userIds, ban.UserId)
	}
	var users []User
	if err := DB.Unscoped().Select("id", "username", "display_name").Where("id IN ?", userIds).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	names := make(map[int]User, len(users))
	for _, user := range users {
		names[user.Id] = user
	}
	for _, ban := range bans {
		var lastPaidAt int64
		DB.Model(&EpayPaymentPayer{}).Where("user_id = ?", ban.UserId).
			Select("COALESCE(MAX(last_paid_at), 0)").Scan(&lastPaidAt)
		items = append(items, EpayPayerBannedUser{
			UserId:         ban.UserId,
			Username:       names[ban.UserId].Username,
			DisplayName:    names[ban.UserId].DisplayName,
			BannedAt:       ban.BannedAt,
			PaymentMethod:  ban.PaymentMethod,
			PayerCount:     ban.PayerCount,
			LastPaidAt:     lastPaidAt,
			PreviousStatus: ban.PreviousStatus,
		})
	}
	return items, total, nil
}

// EpayPayerBanLift is a lift with the user and operator names.
type EpayPayerBanLift struct {
	EpayPayerBan
	Username         string `json:"username"`
	OperatorUsername string `json:"operator_username"`
}

// ListEpayPayerBanLifts returns lifted suspensions, newest first.
func ListEpayPayerBanLifts(pageInfo *common.PageInfo) ([]EpayPayerBanLift, int64, error) {
	query := DB.Model(&EpayPayerBan{}).Where("lifted_at > 0")
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var bans []EpayPayerBan
	if err := query.Order("lifted_at DESC").Order("id DESC").
		Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).
		Find(&bans).Error; err != nil {
		return nil, 0, err
	}
	lifts := make([]EpayPayerBanLift, 0, len(bans))
	if len(bans) == 0 {
		return lifts, total, nil
	}
	ids := make([]int, 0, len(bans)*2)
	for _, ban := range bans {
		ids = append(ids, ban.UserId, ban.OperatorId)
	}
	var users []User
	if err := DB.Unscoped().Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	names := make(map[int]string, len(users))
	for _, user := range users {
		names[user.Id] = user.Username
	}
	for _, ban := range bans {
		lifts = append(lifts, EpayPayerBanLift{
			EpayPayerBan:     ban,
			Username:         names[ban.UserId],
			OperatorUsername: names[ban.OperatorId],
		})
	}
	return lifts, total, nil
}

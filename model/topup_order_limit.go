package model

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"gorm.io/gorm"
)

// EpayOrderLimitMessageKey is the web console message returned when a user has
// too many unpaid WeChat/Alipay Epay orders in the limit window.
const EpayOrderLimitMessageKey = "Create orders too frequently. Please contact the administrator to lift the limit."

// MaxTopUpLimitReleaseNoteLength bounds the administrator note, in characters.
const MaxTopUpLimitReleaseNoteLength = 200

// unpaidTopUpStatuses are the order states that never collected a payment.
// Cancelled and expired orders count too, so a user cannot escape the limit by
// cancelling or waiting.
var unpaidTopUpStatuses = []string{
	common.TopUpStatusPending,
	common.TopUpStatusExpired,
	common.TopUpStatusCancelled,
	common.TopUpStatusFailed,
}

// TopUpLimitRelease records an administrator lifting a user's Epay order
// frequency limit. Only orders created after the latest release count toward
// the limit again.
type TopUpLimitRelease struct {
	Id                  int    `json:"id"`
	UserId              int    `json:"user_id" gorm:"index:idx_tulr_user_time,priority:1"`
	ReleasedAt          int64  `json:"released_at" gorm:"index:idx_tulr_user_time,priority:2"`
	OperatorId          int    `json:"operator_id"`
	OrderCountAtRelease int    `json:"order_count_at_release"`
	Note                string `json:"note" gorm:"type:varchar(255)"`
}

// EpayOrderLimitStatus is a user's standing against the order frequency limit
// at one moment. ReleaseAt is when enough counted orders leave the window for
// the user to order again; it is 0 when the user is not limited.
type EpayOrderLimitStatus struct {
	Limited        bool  `json:"limited"`
	UnpaidCount    int   `json:"unpaid_count"`
	Remaining      int   `json:"remaining"`
	ReleaseAt      int64 `json:"release_at"`
	LastOrderAt    int64 `json:"last_order_at"`
	LastReleasedAt int64 `json:"last_released_at"`
}

// restrictedUnpaidEpayTopUps selects the user's unpaid WeChat/Alipay Epay
// orders. Site-defined Epay methods and every other provider are excluded.
func restrictedUnpaidEpayTopUps(tx *gorm.DB) *gorm.DB {
	return tx.Model(&TopUp{}).
		Where("payment_provider = ? AND payment_method IN ? AND status IN ?",
			PaymentProviderEpay, operation_setting.RestrictedEpayPaymentMethods, unpaidTopUpStatuses)
}

// epayOrderLimitStatus counts the user's unpaid WeChat/Alipay Epay orders
// created inside the window and after the latest administrator release. With
// lock set, the counted rows are read FOR UPDATE; callers must already hold
// the user row lock so concurrent checkouts serialize on it.
func epayOrderLimitStatus(tx *gorm.DB, userId int, limit operation_setting.EpayOrderLimit, now int64, lock bool) (EpayOrderLimitStatus, error) {
	status := EpayOrderLimitStatus{Remaining: limit.MaxUnpaid}
	if !limit.Enabled {
		return status, nil
	}
	var release TopUpLimitRelease
	err := tx.Select("released_at").Where("user_id = ?", userId).
		Order("released_at DESC").Limit(1).Find(&release).Error
	if err != nil {
		return status, err
	}
	status.LastReleasedAt = release.ReleasedAt

	query := restrictedUnpaidEpayTopUps(tx).
		Where("user_id = ? AND create_time >= ?", userId, now-limit.WindowSeconds)
	if release.ReleasedAt > 0 {
		query = query.Where("create_time > ?", release.ReleasedAt)
	}
	if lock {
		query = lockForUpdate(query)
	}
	// PostgreSQL rejects FOR UPDATE with aggregates, so the rows are read and
	// counted here; the window bounds them to a handful per user.
	var createTimes []int64
	if err := query.Order("create_time ASC").Pluck("create_time", &createTimes).Error; err != nil {
		return status, err
	}
	status.UnpaidCount = len(createTimes)
	status.Remaining = max(limit.MaxUnpaid-status.UnpaidCount, 0)
	if status.UnpaidCount > 0 {
		status.LastOrderAt = createTimes[status.UnpaidCount-1]
	}
	if status.UnpaidCount >= limit.MaxUnpaid {
		status.Limited = true
		// Ordering is allowed again once count-max+1 of the oldest orders
		// have left the window.
		status.ReleaseAt = createTimes[status.UnpaidCount-limit.MaxUnpaid] + limit.WindowSeconds
	}
	return status, nil
}

// GetEpayOrderLimitStatus reports the user's current standing without locks.
// RequestEpay uses it to fail fast; the authoritative check runs again inside
// the order creation transaction.
func GetEpayOrderLimitStatus(userId int) (EpayOrderLimitStatus, error) {
	return epayOrderLimitStatus(DB, userId, operation_setting.GetEpayOrderLimit(), common.GetTimestamp(), false)
}

// EpayOrderLimitMessage is the error returned to a limited user. The key has
// no placeholders; release_at lets the web console show when the limit lifts.
func EpayOrderLimitMessage(status EpayOrderLimitStatus, now int64) *common.Message {
	remainingMinutes := max((status.ReleaseAt-now+59)/60, 1)
	return common.NewMessage(EpayOrderLimitMessageKey, map[string]any{
		"release_at":        status.ReleaseAt,
		"remaining_minutes": remainingMinutes,
	})
}

// rejectLimitedEpayOrder is the in-transaction frequency check run before a
// WeChat/Alipay Epay order is inserted.
func rejectLimitedEpayOrder(tx *gorm.DB, topUp *TopUp) error {
	if !operation_setting.IsRestrictedEpayPaymentMethod(topUp.PaymentMethod) {
		return nil
	}
	now := common.GetTimestamp()
	status, err := epayOrderLimitStatus(tx, topUp.UserId, operation_setting.GetEpayOrderLimit(), now, true)
	if err != nil {
		return err
	}
	if status.Limited {
		return EpayOrderLimitMessage(status, now)
	}
	return nil
}

// lockUserRow serializes writers of one user. SQLite has no row locks, so a
// no-op write takes its database write lock before anything is read.
func lockUserRow(tx *gorm.DB, userId int) error {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		result := tx.Model(&User{}).Where("id = ?", userId).UpdateColumn("id", gorm.Expr("id"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	var user User
	return lockForUpdate(tx).Select("id").Where("id = ?", userId).Take(&user).Error
}

// CreateEpayTopUpWithinOrderLimit inserts a redirect-flow WeChat/Alipay Epay
// order after re-checking the frequency limit under the user row lock, so two
// concurrent checkouts cannot both pass the count.
func CreateEpayTopUpWithinOrderLimit(topUp *TopUp) error {
	if topUp == nil || topUp.UserId <= 0 {
		return errors.New("invalid topup")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockUserRow(tx, topUp.UserId); err != nil {
			return err
		}
		if err := rejectLimitedEpayOrder(tx, topUp); err != nil {
			return err
		}
		return tx.Create(topUp).Error
	})
}

// EpayOrderLimitedUser is one row of the administrator's limited-user list.
type EpayOrderLimitedUser struct {
	UserId         int    `json:"user_id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
	UnpaidCount    int    `json:"unpaid_count"`
	LastOrderAt    int64  `json:"last_order_at"`
	ReleaseAt      int64  `json:"release_at"`
	Released       bool   `json:"released"`
	LastReleasedAt int64  `json:"last_released_at"`
}

// limitUserKeywordFilter restricts query to users whose username or display
// name contains keyword, or whose ID equals it.
func limitUserKeywordFilter(query *gorm.DB, keyword string) (*gorm.DB, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return query, nil
	}
	pattern, err := sanitizeLikePattern(keyword)
	if err != nil {
		return nil, err
	}
	pattern = "%" + pattern + "%"
	users := DB.Unscoped().Model(&User{}).Select("id")
	if id, convErr := strconv.Atoi(keyword); convErr == nil {
		users = users.Where("id = ? OR username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'", id, pattern, pattern)
	} else {
		users = users.Where("username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'", pattern, pattern)
	}
	return query.Where("user_id IN (?)", users), nil
}

// ListEpayOrderLimitedUsers computes, from top_ups, the users whose unpaid
// WeChat/Alipay Epay orders in the current window reach the limit. Users an
// administrator released are listed with Released set while their orders are
// still in the window.
func ListEpayOrderLimitedUsers(keyword string, pageInfo *common.PageInfo) ([]EpayOrderLimitedUser, int64, error) {
	limit := operation_setting.GetEpayOrderLimit()
	items := []EpayOrderLimitedUser{}
	if !limit.Enabled {
		return items, 0, nil
	}
	now := common.GetTimestamp()
	grouped := restrictedUnpaidEpayTopUps(DB).
		Where("create_time >= ?", now-limit.WindowSeconds)
	grouped, err := limitUserKeywordFilter(grouped, keyword)
	if err != nil {
		return nil, 0, err
	}
	grouped = grouped.Select("user_id, MAX(create_time) AS last_order_at").
		Group("user_id").
		Having("COUNT(*) >= ?", limit.MaxUnpaid).
		Session(&gorm.Session{})

	var total int64
	if err := DB.Table("(?) AS limited_users", grouped).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []struct {
		UserId      int
		LastOrderAt int64
	}
	if err := grouped.Order("last_order_at DESC").Order("user_id DESC").
		Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 {
		return items, total, nil
	}

	userIds := make([]int, 0, len(rows))
	for _, row := range rows {
		userIds = append(userIds, row.UserId)
	}
	var users []User
	if err := DB.Unscoped().Select("id", "username", "display_name").Where("id IN ?", userIds).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	usersById := make(map[int]User, len(users))
	for _, user := range users {
		usersById[user.Id] = user
	}
	for _, row := range rows {
		status, err := epayOrderLimitStatus(DB, row.UserId, limit, now, false)
		if err != nil {
			return nil, 0, err
		}
		item := EpayOrderLimitedUser{
			UserId:         row.UserId,
			Username:       usersById[row.UserId].Username,
			DisplayName:    usersById[row.UserId].DisplayName,
			UnpaidCount:    status.UnpaidCount,
			LastOrderAt:    row.LastOrderAt,
			ReleaseAt:      status.ReleaseAt,
			Released:       !status.Limited,
			LastReleasedAt: status.LastReleasedAt,
		}
		items = append(items, item)
	}
	return items, total, nil
}

// ReleaseEpayOrderLimit lifts a limited user's order frequency limit: orders
// created up to now no longer count. New unpaid orders count again and can
// limit the user again.
func ReleaseEpayOrderLimit(userId int, operatorId int, note string) (*TopUpLimitRelease, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxTopUpLimitReleaseNoteLength {
		return nil, common.NewMessage("Note cannot exceed {{max}} characters", map[string]any{"max": MaxTopUpLimitReleaseNoteLength})
	}
	limit := operation_setting.GetEpayOrderLimit()
	var release *TopUpLimitRelease
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockUserRow(tx, userId); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("User does not exist")
			}
			return err
		}
		now := common.GetTimestamp()
		status, err := epayOrderLimitStatus(tx, userId, limit, now, true)
		if err != nil {
			return err
		}
		if !status.Limited {
			return common.NewMessage("This user is not currently limited")
		}
		release = &TopUpLimitRelease{
			UserId:              userId,
			ReleasedAt:          now,
			OperatorId:          operatorId,
			OrderCountAtRelease: status.UnpaidCount,
			Note:                note,
		}
		return tx.Create(release).Error
	})
	if err != nil {
		return nil, err
	}
	return release, nil
}

// TopUpLimitReleaseRecord is a release with the user and operator names.
type TopUpLimitReleaseRecord struct {
	TopUpLimitRelease
	Username         string `json:"username"`
	OperatorUsername string `json:"operator_username"`
}

// ListTopUpLimitReleases returns administrator releases, newest first,
// optionally for one user.
func ListTopUpLimitReleases(userId int, pageInfo *common.PageInfo) ([]TopUpLimitReleaseRecord, int64, error) {
	query := DB.Model(&TopUpLimitRelease{})
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var releases []TopUpLimitRelease
	if err := query.Order("released_at DESC").Order("id DESC").
		Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).
		Find(&releases).Error; err != nil {
		return nil, 0, err
	}
	records := make([]TopUpLimitReleaseRecord, 0, len(releases))
	if len(releases) == 0 {
		return records, total, nil
	}
	ids := make([]int, 0, len(releases)*2)
	for _, release := range releases {
		ids = append(ids, release.UserId, release.OperatorId)
	}
	var users []User
	if err := DB.Unscoped().Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	names := make(map[int]string, len(users))
	for _, user := range users {
		names[user.Id] = user.Username
	}
	for _, release := range releases {
		records = append(records, TopUpLimitReleaseRecord{
			TopUpLimitRelease: release,
			Username:          names[release.UserId],
			OperatorUsername:  names[release.OperatorId],
		})
	}
	return records, total, nil
}

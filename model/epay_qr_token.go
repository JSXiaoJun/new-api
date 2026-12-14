package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// Epay QR guard: every WeChat/Alipay Epay QR code points at our own
// /pay/g/<token> entry instead of the gateway. A token belongs to one order and
// is replaced on every refresh, so a screenshot of an old code stops working at
// the entry page even though the order itself stays payable.
const (
	EpayQRTokenStatusActive   = "active"
	EpayQRTokenStatusConsumed = "consumed"
	EpayQRTokenStatusRevoked  = "revoked"
	EpayQRTokenStatusExpired  = "expired"
	// EpayQRTokenStatusPendingConfirm means an expired or already-scanned code
	// was opened by a new device that is waiting for the desktop user to type
	// the eight-digit code shown on that device.
	EpayQRTokenStatusPendingConfirm = "pending_confirm"
	// EpayQRTokenStatusConfirmed means the desktop user approved that device.
	EpayQRTokenStatusConfirmed = "confirmed"

	// EpayQRTokenRetentionDays keeps finished tokens for troubleshooting; the
	// cleanup task deletes non-active rows older than this.
	EpayQRTokenRetentionDays = 7

	EpayQRConfirmCodeLength  = 8
	EpayQRConfirmMaxAttempts = 5
	// EpayQRSessionSeconds is how long one scanner session stays bound to a
	// token, so re-opening the link on the same phone keeps working.
	EpayQRSessionSeconds int64 = 10 * 60
	// EpayQRConfirmSeconds is how long the eight-digit code stays valid.
	EpayQRConfirmSeconds int64 = 120

	// Entry states returned to the landing page.
	EpayQREntryRedirect        = "redirect"
	EpayQREntryWaiting         = "waiting"
	EpayQREntryConfirmRequired = "confirm_required"
)

var (
	ErrEpayQRTokenNotFound       = errors.New("epay qr token not found")
	ErrEpayQRTokenExpired        = errors.New("epay qr token expired")
	ErrEpayQRTokenRevoked        = errors.New("epay qr token revoked")
	ErrEpayQRTokenSessionTaken   = errors.New("epay qr token already opened by another session")
	ErrEpayQRTokenConfirmInvalid = errors.New("epay qr confirm code invalid")
	// ErrEpayQRTopUpClosed means the order behind a scanned code already ended:
	// it was paid, cancelled or expired.
	ErrEpayQRTopUpClosed = errors.New("epay qr top up closed")
)

// EpayQRToken is one QR code's identity: which order it belongs to, when it
// stops working, and which scanner session is allowed to keep using it.
type EpayQRToken struct {
	Id            int    `json:"id"`
	Token         string `json:"-" gorm:"type:varchar(64);uniqueIndex"`
	TradeNo       string `json:"trade_no" gorm:"type:varchar(255);index:idx_eqt_trade"`
	UserId        int    `json:"user_id" gorm:"index:idx_eqt_user"`
	PaymentMethod string `json:"payment_method" gorm:"type:varchar(50)"`
	CreateTime    int64  `json:"create_time"`
	ExpiresAt     int64  `json:"expires_at" gorm:"index:idx_eqt_expires"`
	ConsumedAt    int64  `json:"consumed_at"`
	// SessionHash is sha256 of the scanner's anonymous qr_session cookie. Empty
	// until the first scan binds it.
	SessionHash      string `json:"-" gorm:"type:varchar(64)"`
	SessionExpiresAt int64  `json:"session_expires_at"`
	ClientIp         string `json:"client_ip" gorm:"type:varchar(64)"`
	ConfirmCode      string `json:"confirm_code,omitempty" gorm:"type:varchar(8)"`
	ConfirmExpiresAt int64  `json:"confirm_expires_at"`
	ConfirmAttempts  int    `json:"confirm_attempts"`
	Status           string `json:"status" gorm:"type:varchar(20);index:idx_eqt_status"`
}

// GenerateEpayQRToken returns a 32-character URL-safe random token.
func GenerateEpayQRToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// GenerateEpayQRSessionId returns the anonymous session id stored in the
// scanner's cookie. Only its hash reaches the database.
func GenerateEpayQRSessionId() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HashEpayQRSession turns a session id into the stored form. Session ids never
// reach the database in clear text.
func HashEpayQRSession(sessionId string) string {
	sum := sha256.Sum256([]byte(sessionId))
	return hex.EncodeToString(sum[:])
}

// NewEpayQRToken builds an unbound active token for tradeNo.
func NewEpayQRToken(tradeNo string, userId int, paymentMethod string, ttlSeconds int) (*EpayQRToken, error) {
	token, err := GenerateEpayQRToken()
	if err != nil {
		return nil, err
	}
	code, err := randomEpayConfirmCode()
	if err != nil {
		return nil, err
	}
	now := common.GetTimestamp()
	return &EpayQRToken{
		Token:            token,
		TradeNo:          tradeNo,
		UserId:           userId,
		PaymentMethod:    paymentMethod,
		CreateTime:       now,
		ExpiresAt:        now + int64(ttlSeconds),
		ConfirmCode:      code,
		ConfirmExpiresAt: now + EpayQRConfirmSeconds,
		Status:           EpayQRTokenStatusActive,
	}, nil
}

func randomEpayConfirmCode() (string, error) {
	buf := make([]byte, EpayQRConfirmCodeLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	digits := make([]byte, EpayQRConfirmCodeLength)
	for i, b := range buf {
		digits[i] = '0' + b%10
	}
	return string(digits), nil
}

// CreateEpayQRToken revokes the order's previous open tokens and stores a new
// one, so exactly one code works at a time.
func CreateEpayQRToken(tradeNo string, userId int, paymentMethod string, ttlSeconds int) (*EpayQRToken, error) {
	token, err := NewEpayQRToken(tradeNo, userId, paymentMethod, ttlSeconds)
	if err != nil {
		return nil, err
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := revokeOpenEpayQRTokens(tx, tradeNo); err != nil {
			return err
		}
		return tx.Create(token).Error
	})
	if err != nil {
		return nil, err
	}
	common.SysLog(common.LogText("epay qr token issued ref=%s trade_no=%s user_id=%d method=%s ttl=%ds",
		epayQRTokenLogRef(token.Token), tradeNo, userId, paymentMethod, ttlSeconds))
	return token, nil
}

// epayQRTokenLogRef is the only form of a token that may reach the logs: the
// first eight characters identify the code without making the log a key.
func epayQRTokenLogRef(token string) string {
	if len(token) > 8 {
		return token[:8] + "…"
	}
	return token
}

func revokeOpenEpayQRTokens(tx *gorm.DB, tradeNo string) error {
	return tx.Model(&EpayQRToken{}).
		Where("trade_no = ? AND status IN ?", tradeNo,
			[]string{EpayQRTokenStatusActive, EpayQRTokenStatusConsumed,
				EpayQRTokenStatusPendingConfirm, EpayQRTokenStatusConfirmed}).
		Update("status", EpayQRTokenStatusRevoked).Error
}

// RevokeEpayQRTokens marks every open token of an order as revoked. It runs
// when the order succeeds, is cancelled or expires.
func RevokeEpayQRTokens(tradeNo string) error {
	return revokeOpenEpayQRTokens(DB, tradeNo)
}

// closeEpayQRTokensTx stores the final status for an order's open tokens inside
// the caller's transaction.
func closeEpayQRTokensTx(tx *gorm.DB, tradeNo string, status string) error {
	return tx.Model(&EpayQRToken{}).
		Where("trade_no = ? AND status IN ?", tradeNo,
			[]string{EpayQRTokenStatusActive, EpayQRTokenStatusConsumed,
				EpayQRTokenStatusPendingConfirm, EpayQRTokenStatusConfirmed}).
		Update("status", status).Error
}

// CloseEpayQRTokens stores the final status for an order's open tokens.
func CloseEpayQRTokens(tradeNo string, status string) error {
	return closeEpayQRTokensTx(DB, tradeNo, status)
}

// CountEpayQRTokenRefreshes counts the codes issued for an order, which bounds
// how often a client may refresh.
func CountEpayQRTokenRefreshes(tradeNo string) (int64, error) {
	var count int64
	err := DB.Model(&EpayQRToken{}).Where("trade_no = ?", tradeNo).Count(&count).Error
	return count, err
}

// EpayQRTokenEntry is the outcome of opening a token link.
type EpayQRTokenEntry struct {
	Token *EpayQRToken
	// State is one of EpayQREntryRedirect, EpayQREntryWaiting or
	// EpayQREntryConfirmRequired.
	State string
	// BoundSession is true when this request bound the token to the session.
	BoundSession bool
}

// OpenEpayQRToken checks a scanned token and binds it to the scanner session.
//
// A valid token accepts one session; a second session, and any session opening
// an expired or replaced code, needs the desktop user to type the eight-digit
// code shown on the device (allowConfirm, EpayQRConfirmSeconds). Re-entering
// from the bound session within the session window is idempotent.
func OpenEpayQRToken(rawToken string, sessionHash string, clientIp string, allowConfirm bool) (*EpayQRTokenEntry, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" || sessionHash == "" {
		return nil, ErrEpayQRTokenNotFound
	}
	entry := &EpayQRTokenEntry{}
	// A refused entry still persists its side effects (expiry, confirm
	// attempts), so the transaction closure records the outcome and commits,
	// and the caller gets the error afterwards.
	var outcome error
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token EpayQRToken
		err := lockForUpdate(tx).Where("token = ?", rawToken).Take(&token).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			outcome = ErrEpayQRTokenNotFound
			return nil
		}
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if token.Status != EpayQRTokenStatusPendingConfirm && token.Status != EpayQRTokenStatusConfirmed &&
			now > token.ExpiresAt {
			token.Status = EpayQRTokenStatusExpired
		}
		switch token.Status {
		case EpayQRTokenStatusRevoked:
			outcome = ErrEpayQRTokenRevoked
			return nil
		case EpayQRTokenStatusActive:
			token.SessionHash = sessionHash
			token.SessionExpiresAt = now + EpayQRSessionSeconds
			token.ConsumedAt = now
			token.ClientIp = clientIp
			token.Status = EpayQRTokenStatusConsumed
			entry.State = EpayQREntryRedirect
			entry.BoundSession = true
		case EpayQRTokenStatusConsumed:
			if token.SessionHash == sessionHash && now <= token.SessionExpiresAt {
				token.SessionExpiresAt = now + EpayQRSessionSeconds
				token.ClientIp = clientIp
				entry.State = EpayQREntryRedirect
				break
			}
			if !isNewestEpayQRToken(tx, &token) {
				outcome = ErrEpayQRTokenRevoked
				return nil
			}
			outcome = beginEpayQRConfirm(tx, &token, sessionHash, clientIp, now, allowConfirm, entry)
			return outcomeOrCommitErr(outcome, tx, &token)
		case EpayQRTokenStatusPendingConfirm:
			if token.SessionHash == sessionHash && now <= token.SessionExpiresAt {
				entry.State = EpayQREntryWaiting
				entry.Token = &token
				return nil
			}
			outcome = beginEpayQRConfirm(tx, &token, sessionHash, clientIp, now, allowConfirm, entry)
			return outcomeOrCommitErr(outcome, tx, &token)
		case EpayQRTokenStatusConfirmed:
			if token.SessionHash == sessionHash && now <= token.SessionExpiresAt {
				entry.State = EpayQREntryRedirect
				break
			}
			outcome = ErrEpayQRTokenSessionTaken
			return nil
		default: // expired
			if !isNewestEpayQRToken(tx, &token) {
				outcome = ErrEpayQRTokenExpired
				return nil
			}
			outcome = beginEpayQRConfirm(tx, &token, sessionHash, clientIp, now, allowConfirm, entry)
			return outcomeOrCommitErr(outcome, tx, &token)
		}
		entry.Token = &token
		return tx.Model(&EpayQRToken{}).Where("id = ?", token.Id).Updates(map[string]any{
			"session_hash":       token.SessionHash,
			"session_expires_at": token.SessionExpiresAt,
			"consumed_at":        token.ConsumedAt,
			"client_ip":          token.ClientIp,
			"status":             token.Status,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		common.SysLog(common.LogText("epay qr token refused ref=%s ip=%s reason=%q",
			epayQRTokenLogRef(rawToken), clientIp, outcome.Error()))
		return nil, outcome
	}
	common.SysLog(common.LogText("epay qr token opened ref=%s trade_no=%s state=%s bound=%t ip=%s",
		epayQRTokenLogRef(rawToken), entry.Token.TradeNo, entry.State, entry.BoundSession, clientIp))
	return entry, nil
}

// isNewestEpayQRToken reports whether token is the order's current code. Only
// the current code may start a confirmation request, so a screenshot of an old
// refresh stays dead.
func isNewestEpayQRToken(tx *gorm.DB, token *EpayQRToken) bool {
	var newestId int
	if err := tx.Model(&EpayQRToken{}).Where("trade_no = ?", token.TradeNo).
		Select("MAX(id)").Scan(&newestId).Error; err != nil {
		return false
	}
	return newestId == token.Id
}

// outcomeOrCommitErr persists the confirm request the caller decided on (which
// is not an error for the API) and reports whether anything failed.
func outcomeOrCommitErr(outcome error, tx *gorm.DB, token *EpayQRToken) error {
	return tx.Model(&EpayQRToken{}).Where("id = ?", token.Id).Updates(map[string]any{
		"session_hash":       token.SessionHash,
		"session_expires_at": token.SessionExpiresAt,
		"client_ip":          token.ClientIp,
		"confirm_code":       token.ConfirmCode,
		"confirm_expires_at": token.ConfirmExpiresAt,
		"confirm_attempts":   token.ConfirmAttempts,
		"status":             token.Status,
	}).Error
}

// beginEpayQRConfirm registers this session as waiting for the desktop user to
// type the code shown on the device. It reports ErrEpayQRTokenSessionTaken when
// the confirm flow is disabled, and ErrEpayQRTokenExpired when the pending code
// already timed out.
func beginEpayQRConfirm(tx *gorm.DB, token *EpayQRToken, sessionHash string, clientIp string, now int64, allowConfirm bool, entry *EpayQRTokenEntry) error {
	if !allowConfirm {
		if token.Status == EpayQRTokenStatusExpired {
			return ErrEpayQRTokenExpired
		}
		return ErrEpayQRTokenSessionTaken
	}
	if token.Status == EpayQRTokenStatusPendingConfirm && token.SessionHash == sessionHash && now > token.ConfirmExpiresAt {
		return ErrEpayQRTokenExpired
	}
	code, err := randomEpayConfirmCode()
	if err != nil {
		return err
	}
	token.SessionHash = sessionHash
	token.SessionExpiresAt = now + EpayQRConfirmSeconds
	token.ClientIp = clientIp
	token.ConfirmCode = code
	token.ConfirmExpiresAt = now + EpayQRConfirmSeconds
	token.ConfirmAttempts = 0
	token.Status = EpayQRTokenStatusPendingConfirm
	entry.State = EpayQREntryConfirmRequired
	entry.Token = token
	return nil
}

// ConfirmEpayQRToken approves the session that is waiting for confirmation.
// sessionHash may be empty when the desktop user confirms, in which case the
// waiting scanner session is approved as-is; a non-empty value must match it.
func ConfirmEpayQRToken(rawToken string, sessionHash string, code string) (*EpayQRToken, error) {
	rawToken = strings.TrimSpace(rawToken)
	code = strings.TrimSpace(code)
	var result EpayQRToken
	// A wrong code still counts as an attempt, so the outcome is returned after
	// the transaction commits instead of rolling the counter back.
	var outcome error
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token EpayQRToken
		err := lockForUpdate(tx).Where("token = ?", rawToken).Take(&token).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			outcome = ErrEpayQRTokenNotFound
			return nil
		}
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		switch token.Status {
		case EpayQRTokenStatusRevoked:
			outcome = ErrEpayQRTokenRevoked
			return nil
		case EpayQRTokenStatusPendingConfirm:
		default:
			outcome = ErrEpayQRTokenSessionTaken
			return nil
		}
		if now > token.ConfirmExpiresAt {
			outcome = ErrEpayQRTokenExpired
			return nil
		}
		if sessionHash != "" && token.SessionHash != sessionHash {
			outcome = ErrEpayQRTokenSessionTaken
			return nil
		}
		if token.ConfirmAttempts >= EpayQRConfirmMaxAttempts {
			if err := tx.Model(&EpayQRToken{}).Where("id = ?", token.Id).
				Update("status", EpayQRTokenStatusRevoked).Error; err != nil {
				return err
			}
			outcome = ErrEpayQRTokenRevoked
			return nil
		}
		if code != token.ConfirmCode {
			if err := tx.Model(&EpayQRToken{}).Where("id = ?", token.Id).
				UpdateColumn("confirm_attempts", gorm.Expr("confirm_attempts + 1")).Error; err != nil {
				return err
			}
			outcome = ErrEpayQRTokenConfirmInvalid
			return nil
		}
		token.SessionExpiresAt = now + EpayQRSessionSeconds
		token.ConsumedAt = now
		token.Status = EpayQRTokenStatusConfirmed
		if err := tx.Model(&EpayQRToken{}).Where("id = ?", token.Id).Updates(map[string]any{
			"session_expires_at": token.SessionExpiresAt,
			"consumed_at":        token.ConsumedAt,
			"status":             token.Status,
		}).Error; err != nil {
			return err
		}
		result = token
		return nil
	})
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		common.SysLog(common.LogText("epay qr confirm refused ref=%s reason=%q",
			epayQRTokenLogRef(rawToken), outcome.Error()))
		return nil, outcome
	}
	common.SysLog(common.LogText("epay qr confirm accepted ref=%s trade_no=%s user_id=%d",
		epayQRTokenLogRef(rawToken), result.TradeNo, result.UserId))
	return &result, nil
}

// EpayQRSessionState reports what the landing page or the polling device should
// do next without changing the token.
func EpayQRSessionState(rawToken string, sessionHash string) (string, *EpayQRToken, error) {
	var token EpayQRToken
	err := DB.Where("token = ?", strings.TrimSpace(rawToken)).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil, ErrEpayQRTokenNotFound
	}
	if err != nil {
		return "", nil, err
	}
	now := common.GetTimestamp()
	switch token.Status {
	case EpayQRTokenStatusConfirmed:
		if token.SessionHash == sessionHash && now <= token.SessionExpiresAt {
			return EpayQREntryRedirect, &token, nil
		}
	case EpayQRTokenStatusPendingConfirm:
		if token.SessionHash == sessionHash && now <= token.SessionExpiresAt && now <= token.ConfirmExpiresAt {
			return EpayQREntryWaiting, &token, nil
		}
	}
	return "", &token, ErrEpayQRTokenExpired
}

// ResolveEpayQRScanLink maps a scanned code to the gateway link of its order.
//
// It is the stateless counterpart of OpenEpayQRToken and backs the scan when
// the eight-digit handshake is off. In that mode a code is only a deadline-bound
// alias of the order's link, so it must not be bound to one scanner session:
// the apps people scan with fetch a link to build their preview card before the
// payer taps it, and that earlier request carries no qr_session cookie. Binding
// the first request would make the payer's own tap look like a second device and
// refuse a perfectly valid code.
func ResolveEpayQRScanLink(rawToken string, now int64) (string, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return "", ErrEpayQRTokenNotFound
	}
	token, err := GetEpayQRTokenByToken(rawToken)
	if err != nil {
		return "", err
	}
	switch token.Status {
	case EpayQRTokenStatusRevoked:
		return "", ErrEpayQRTokenRevoked
	case EpayQRTokenStatusExpired:
		return "", ErrEpayQRTokenExpired
	}
	if now > token.ExpiresAt {
		return "", ErrEpayQRTokenExpired
	}
	topUp := GetTopUpByTradeNo(token.TradeNo)
	if topUp == nil || topUp.PaymentProvider != PaymentProviderEpay {
		return "", ErrEpayQRTokenNotFound
	}
	if topUp.Status != common.TopUpStatusPending {
		return "", ErrEpayQRTopUpClosed
	}
	if strings.TrimSpace(topUp.QRCode) == "" {
		return "", ErrEpayQRTokenExpired
	}
	return topUp.QRCode, nil
}

// GetEpayQRTokenByToken looks a token up by its raw value.
func GetEpayQRTokenByToken(rawToken string) (*EpayQRToken, error) {
	var token EpayQRToken
	err := DB.Where("token = ?", strings.TrimSpace(rawToken)).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrEpayQRTokenNotFound
	}
	if err != nil {
		return nil, err
	}
	return &token, nil
}

// GetEpayQRTokenForTrade returns the newest token issued for an order.
func GetEpayQRTokenForTrade(tradeNo string) (*EpayQRToken, error) {
	var token EpayQRToken
	err := DB.Where("trade_no = ?", tradeNo).Order("id DESC").Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrEpayQRTokenNotFound
	}
	if err != nil {
		return nil, err
	}
	return &token, nil
}

// CleanupEpayQRTokens deletes finished tokens past the retention window. Active
// tokens are never deleted.
func CleanupEpayQRTokens(now int64) (int64, error) {
	cutoff := now - EpayQRTokenRetentionDays*24*60*60
	result := DB.Where("status <> ? AND expires_at < ?", EpayQRTokenStatusActive, cutoff).
		Delete(&EpayQRToken{})
	return result.RowsAffected, result.Error
}

package controller

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// GetEpayOrderLimitStatus tells the authenticated user whether new WeChat or
// Alipay Epay orders are currently limited, for display only.
func GetEpayOrderLimitStatus(c *gin.Context) {
	limit := operation_setting.GetEpayOrderLimit()
	status, err := model.GetEpayOrderLimitStatus(c.GetInt("id"))
	if err != nil {
		common.SysError(common.LogText("failed to read epay order limit status: %s", err.Error()))
		common.ApiErrorT(c, "Failed to load the order limit status")
		return
	}
	common.ApiSuccess(c, gin.H{
		"enabled":        limit.Enabled,
		"limited":        status.Limited,
		"window_minutes": limit.WindowSeconds / 60,
		"max_unpaid":     limit.MaxUnpaid,
		"unpaid_count":   status.UnpaidCount,
		"remaining":      status.Remaining,
		"release_at":     status.ReleaseAt,
	})
}

// ListEpayOrderLimitedUsers lists the users currently limited by unpaid
// WeChat/Alipay Epay orders, computed from the order table.
func ListEpayOrderLimitedUsers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	items, total, err := model.ListEpayOrderLimitedUsers(c.Query("keyword"), pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

type releaseEpayOrderLimitRequest struct {
	UserId int    `json:"user_id"`
	Note   string `json:"note"`
}

// ReleaseEpayOrderLimit lets an administrator lift a user's order limit until
// the user creates enough new unpaid orders again.
func ReleaseEpayOrderLimit(c *gin.Context) {
	var req releaseEpayOrderLimitRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.UserId <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	release, err := model.ReleaseEpayOrderLimit(req.UserId, c.GetInt("id"), req.Note)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, req.UserId, "topup.limit_release", map[string]any{
		"target_user_id": req.UserId,
		"order_count":    release.OrderCountAtRelease,
		"note":           release.Note,
	})
	common.ApiSuccess(c, release)
}

// ListTopUpLimitReleases lists administrator releases, optionally for one user.
func ListTopUpLimitReleases(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := 0
	if raw := c.Query("user_id"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			common.ApiErrorT(c, "Invalid user ID")
			return
		}
		userId = parsed
	}
	records, total, err := model.ListTopUpLimitReleases(userId, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(records)
	common.ApiSuccess(c, pageInfo)
}

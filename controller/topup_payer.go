package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// ListEpayPayerBannedUsers lists the accounts suspended because too many
// different payer accounts funded their WeChat/Alipay top-ups.
func ListEpayPayerBannedUsers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	items, total, err := model.ListEpayPayerBannedUsers(c.Query("keyword"), pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

type liftEpayPayerBanRequest struct {
	UserId int    `json:"user_id"`
	Note   string `json:"note"`
}

// LiftEpayPayerBan ends a payer suspension and restores the account status it
// had before the ban.
func LiftEpayPayerBan(c *gin.Context) {
	var req liftEpayPayerBanRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.UserId <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	ban, err := model.LiftEpayPayerBan(req.UserId, c.GetInt("id"), req.Note)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, req.UserId, "topup.payer_ban_lift", map[string]any{
		"target_user_id": req.UserId,
		"payment_method": ban.PaymentMethod,
		"payer_count":    ban.PayerCount,
		"note":           ban.Note,
	})
	common.ApiSuccess(c, ban)
}

// ListEpayPayerBanLifts lists payer-ban lifts with the user and operator names.
func ListEpayPayerBanLifts(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	lifts, total, err := model.ListEpayPayerBanLifts(pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(lifts)
	common.ApiSuccess(c, pageInfo)
}

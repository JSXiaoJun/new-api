package controller

// This file is a project-local addition (not upstream new-api code): the HTTP
// surface of the compact incremental log feed.

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// GetSlimLogs serves one page of the incremental log feed, oldest first.
//
//	GET /api/log/slim?since_id=0&limit=500&type=2&group=xxx
//
// On ClickHouse the id cursor is unavailable (its logs table defaults id to 0),
// so clients advance with since_created_at + since_request_id instead; every
// response returns both cursor forms.
func GetSlimLogs(c *gin.Context) {
	sinceId, err := strconv.Atoi(c.DefaultQuery("since_id", "0"))
	if err != nil || sinceId < 0 {
		common.ApiErrorMsg(c, "invalid since_id")
		return
	}
	sinceCreatedAt, err := strconv.ParseInt(c.DefaultQuery("since_created_at", "0"), 10, 64)
	if err != nil || sinceCreatedAt < 0 {
		common.ApiErrorMsg(c, "invalid since_created_at")
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "500"))
	if err != nil {
		limit = 500
	}
	if limit < 1 || limit > 2000 {
		common.ApiErrorMsg(c, "limit must be between 1 and 2000")
		return
	}
	logType, _ := strconv.Atoi(c.DefaultQuery("type", "0"))

	items, hasMore, err := model.GetSlimLogs(model.SlimLogFilter{
		SinceId:        sinceId,
		SinceCreatedAt: sinceCreatedAt,
		SinceRequestId: c.Query("since_request_id"),
		Limit:          limit,
		Type:           logType,
		Group:          c.Query("group"),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}

	nextId, nextCreatedAt, nextRequestId := sinceId, sinceCreatedAt, c.Query("since_request_id")
	if len(items) > 0 {
		last := items[len(items)-1]
		nextId, nextCreatedAt, nextRequestId = last.Id, last.CreatedAt, last.RequestId
	}
	common.ApiSuccess(c, gin.H{
		"items":           items,
		"next_since_id":   nextId,
		"next_created_at": nextCreatedAt,
		"next_request_id": nextRequestId,
		"has_more":        hasMore,
	})
}

// GetSlimLogMaxId reports the newest row position for a client that starts
// syncing from the live edge.
func GetSlimLogMaxId(c *gin.Context) {
	maxId, maxCreatedAt, err := model.MaxLogCursor()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"max_id":         maxId,
		"max_created_at": maxCreatedAt,
	})
}

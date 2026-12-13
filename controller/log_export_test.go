package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// callLogHandler runs a log handler as the given user and returns the JSON
// lines of the response.
func callLogHandler(t *testing.T, handler gin.HandlerFunc, userId int, role int, query string) []map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log?"+query, nil)
	ctx.Set("id", userId)
	ctx.Set("role", role)
	handler(ctx)
	var lines []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(recorder.Body.String()), "\n") {
		var value map[string]any
		require.NoError(t, common.UnmarshalJsonStr(line, &value))
		lines = append(lines, value)
	}
	return lines
}

func exportedRequestIds(lines []map[string]any) []any {
	ids := make([]any, 0, len(lines))
	for _, line := range lines[:len(lines)-1] {
		ids = append(ids, line["request_id"])
	}
	return ids
}

// seedExportLogs stores logs of two users: three in the last hour and one
// from 400 days ago.
func seedExportLogs(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, now int64) {
	t.Helper()
	require.NoError(t, mainDB.Create(&model.Channel{Id: 9, Name: "primary"}).Error)
	logs := []model.Log{
		{UserId: 1, Username: "alice", CreatedAt: now - 3600, Type: model.LogTypeConsume, ModelName: "gpt-a", ChannelId: 9, Quota: 10, RequestId: "a-1", Other: `{"admin_info":{"use_channel":["9"]}}`},
		{UserId: 2, Username: "bob", CreatedAt: now - 1800, Type: model.LogTypeConsume, ModelName: "gpt-b", ChannelId: 9, Quota: 20, RequestId: "b-1"},
		{UserId: 1, Username: "alice", CreatedAt: now - 60, Type: model.LogTypeError, ModelName: "gpt-a", RequestId: "a-2"},
		{UserId: 1, Username: "alice", CreatedAt: now - 400*24*3600, Type: model.LogTypeConsume, ModelName: "gpt-a", RequestId: "a-old"},
	}
	for i := range logs {
		require.NoError(t, logDB.Create(&logs[i]).Error)
	}
}

func useLogExportDatabases(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, mainType common.DatabaseType, logType common.DatabaseType) {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousMemory := common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB = mainDB, logDB
	common.SetDatabaseTypes(mainType, logType)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousMemory
	})
}

func TestLogExportDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, isolatedDSN := newAuditTestDatabase(t, tc.kind, dsn)
			mainDB, mainType := db, tc.typ
			if tc.kind == "clickhouse" {
				mainDB, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
			}
			useLogExportDatabases(t, mainDB, db, mainType, tc.typ)
			require.NoError(t, mainDB.AutoMigrate(&model.Channel{}))
			if tc.kind == "clickhouse" {
				t.Setenv("LOG_SQL_DSN", isolatedDSN)
				require.NoError(t, model.InitLogDB())
			} else {
				require.NoError(t, db.AutoMigrate(&model.Log{}))
			}
			versionSQL := "SELECT version()"
			if tc.kind == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, model.LOG_DB.Raw(versionSQL).Scan(&version).Error)
			t.Logf("log database: %s %s", tc.kind, version)
			now := time.Now().Unix()
			seedExportLogs(t, mainDB, model.LOG_DB, now)
			query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now+3600)

			listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, query)[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])
			listed = callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query+"&username=alice")[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

			own := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, query)
			require.Len(t, own, 3)
			assert.Equal(t, []any{"a-2", "a-1"}, exportedRequestIds(own))
			assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{"count": float64(2)}}, own[2])
			assert.Equal(t, float64(1), own[0]["id"], "user exports carry list positions, not row ids")
			assert.Empty(t, own[1]["channel_name"])
			assert.NotContains(t, own[1]["other"], "admin_info")

			all := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=gpt-%25")
			require.Len(t, all, 4)
			assert.Equal(t, []any{"a-2", "b-1", "a-1"}, exportedRequestIds(all))
			assert.Equal(t, "primary", all[2]["channel_name"])
			assert.Contains(t, all[2]["other"], "admin_info")
			assert.Equal(t, true, all[3]["success"])
		})
	}
}

func TestLogExportRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.QuotaData{}))
	now := time.Now().Unix()
	seedExportLogs(t, db, db, now)
	logSetting := operation_setting.GetLogSetting()
	previousSetting := *logSetting
	t.Cleanup(func() { *logSetting = previousSetting })
	recent := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now)
	tooLong := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-366*24*3600, now)

	t.Run("time range", func(t *testing.T) {
		rejected := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, tooLong)
		require.Len(t, rejected, 1)
		assert.Equal(t, false, rejected[0]["success"])
		assert.Equal(t, "The time range cannot exceed {{days}} days", rejected[0]["message_key"])
		assert.Equal(t, map[string]any{"days": float64(365)}, rejected[0]["message_params"])

		assert.Equal(t, false, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, false, callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 3, common.RoleAdminUser, tooLong)[0]["success"], "administrators search their own logs without a limit")

		// The dashboard follows the same range instead of its old one-month limit.
		fortyDays := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-40*24*3600, now)
		for _, handler := range []gin.HandlerFunc{GetUserQuotaDates, GetUserFlowQuotaDates} {
			assert.Equal(t, "The time range cannot exceed {{days}} days", callLogHandler(t, handler, 1, common.RoleCommonUser, tooLong)[0]["message_key"])
			assert.Equal(t, true, callLogHandler(t, handler, 1, common.RoleCommonUser, fortyDays)[0]["success"])
		}

		// Without a start, a user's search reaches back the whole range.
		listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, "")[0]
		assert.Equal(t, true, listed["success"])
		assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

		logSetting.MaxRangeDays = 400
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		logSetting.MaxRangeDays = previousSetting.MaxRangeDays
	})

	t.Run("user export switch", func(t *testing.T) {
		logSetting.UserExportEnabled = false
		t.Cleanup(func() { logSetting.UserExportEnabled = previousSetting.UserExportEnabled })
		disabled := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, disabled, 1)
		assert.Equal(t, "Log export is disabled", disabled[0]["message_key"])
		assert.Equal(t, true, callLogHandler(t, ExportUserLogs, 3, common.RoleAdminUser, recent)[0]["success"], "administrators export their own logs even when users cannot")
	})

	t.Run("one export per user", func(t *testing.T) {
		release, ok, err := service.AcquireLogExportLock(1)
		require.NoError(t, err)
		require.True(t, ok)
		busy := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, busy, 1)
		assert.Equal(t, "Another log export is running. Try again after it finishes.", busy[0]["message_key"])
		other := callLogHandler(t, ExportUserLogs, 2, common.RoleCommonUser, recent)
		assert.Equal(t, true, other[len(other)-1]["success"], "other users are not blocked")
		release()
		assert.Len(t, callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent), 3)
	})
}

func TestAcquireLogExportLock(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%v", useRedis), func(t *testing.T) {
			previousRedis, previousClient := common.RedisEnabled, common.RDB
			common.RedisEnabled = useRedis
			if useRedis {
				server := miniredis.RunT(t)
				common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
				require.NoError(t, common.RDB.Ping(context.Background()).Err())
			}
			t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

			release, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			require.True(t, ok)
			_, ok, err = service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.False(t, ok, "a second export of the same user must wait")
			releaseOther, ok, err := service.AcquireLogExportLock(2)
			require.NoError(t, err)
			assert.True(t, ok)
			releaseOther()
			release()
			releaseAgain, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.True(t, ok, "a finished export frees the user")
			releaseAgain()
		})
	}
}

// seedSlimLogs stores four logs with distinct cursors: three consume logs
// (two groups), an error log, and every field the slim feed flattens out of
// `other` on the second consume log.
func seedSlimLogs(t *testing.T, logDB *gorm.DB, now int64) {
	t.Helper()
	other := `{"cache_tokens":58000,"cache_creation_tokens":4200,` +
		`"cache_creation_tokens_5m":3000,"cache_creation_tokens_1h":1200,` +
		`"upstream_duration":27.412,"gateway_overhead":12,"frt":2108,` +
		`"admin_info":{"channel_affinity":{"key_fp":"3a85d379"}},` +
		`"root_info":{"response_body":"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_011ChcaLEFGt6SmUWlFf7roW\"}}"}}`
	logs := []model.Log{
		{UserId: 1, Username: "alice", CreatedAt: now - 50, Type: model.LogTypeConsume, ModelName: "claude-a", ChannelId: 9, Group: "g1", PromptTokens: 100, CompletionTokens: 20, UseTime: 27, IsStream: true, RequestId: "slim-1"},
		{UserId: 1, Username: "alice", CreatedAt: now - 40, Type: model.LogTypeConsume, ModelName: "claude-b", ChannelId: 9, Group: "g2", PromptTokens: 10, CompletionTokens: 2, RequestId: "slim-2", Other: other},
		{UserId: 1, Username: "alice", CreatedAt: now - 30, Type: model.LogTypeError, ModelName: "claude-a", Group: "g1", RequestId: "slim-3", Other: `{"frt":-1000}`},
		{UserId: 1, Username: "alice", CreatedAt: now - 20, Type: model.LogTypeConsume, ModelName: "claude-c", Group: "g1", PromptTokens: 7, CompletionTokens: 3, RequestId: "slim-4"},
	}
	for i := range logs {
		require.NoError(t, logDB.Create(&logs[i]).Error)
	}
}

func slimPage(t *testing.T, handler gin.HandlerFunc, query string) map[string]any {
	t.Helper()
	body := callLogHandler(t, handler, 3, common.RoleAdminUser, query)
	require.Len(t, body, 1)
	require.Equal(t, true, body[0]["success"], body[0]["message"])
	data, ok := body[0]["data"].(map[string]any)
	require.True(t, ok)
	return data
}

func slimItemsByRequestId(data map[string]any) map[string]map[string]any {
	items := data["items"].([]any)
	byId := make(map[string]map[string]any, len(items))
	for _, item := range items {
		row := item.(map[string]any)
		byId[row["request_id"].(string)] = row
	}
	return byId
}

func slimRequestIds(data map[string]any) []string {
	items := data["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.(map[string]any)["request_id"].(string))
	}
	return ids
}

func slimCursorQuery(data map[string]any) string {
	return fmt.Sprintf("since_id=%d&since_created_at=%d&since_request_id=%s",
		int64(data["next_since_id"].(float64)),
		int64(data["next_created_at"].(float64)),
		url.QueryEscape(data["next_request_id"].(string)))
}

// TestSlimLogDatabaseMatrix exercises the incremental feed on every supported
// log database. MySQL, PostgreSQL and ClickHouse cases run only when their DSN
// is configured.
func TestSlimLogDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, isolatedDSN := newAuditTestDatabase(t, tc.kind, dsn)
			// The SQLite branch of the helper keeps its connection open, which
			// blocks the temp directory cleanup on Windows.
			t.Cleanup(func() {
				if sqlDB, err := db.DB(); err == nil {
					_ = sqlDB.Close()
				}
			})
			mainDB, mainType := db, tc.typ
			if tc.kind == "clickhouse" {
				mainDB, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
			}
			useLogExportDatabases(t, mainDB, db, mainType, tc.typ)
			if tc.kind == "clickhouse" {
				t.Setenv("LOG_SQL_DSN", isolatedDSN)
				require.NoError(t, model.InitLogDB())
			} else {
				require.NoError(t, db.AutoMigrate(&model.Log{}))
			}
			now := time.Now().Unix()
			seedSlimLogs(t, model.LOG_DB, now)

			first := slimPage(t, GetSlimLogs, "limit=2")
			assert.Equal(t, []string{"slim-1", "slim-2"}, slimRequestIds(first))
			assert.Equal(t, true, first["has_more"])
			lastOfFirst := first["items"].([]any)[1].(map[string]any)
			assert.EqualValues(t, lastOfFirst["id"], first["next_since_id"])
			assert.EqualValues(t, now-40, first["next_created_at"])
			assert.Equal(t, "slim-2", first["next_request_id"])

			second := slimPage(t, GetSlimLogs, slimCursorQuery(first)+"&limit=2")
			assert.Equal(t, []string{"slim-3", "slim-4"}, slimRequestIds(second), "the cursor neither repeats nor skips rows")
			assert.Equal(t, false, second["has_more"])

			flattened := slimItemsByRequestId(slimPage(t, GetSlimLogs, "limit=10"))["slim-2"]
			assert.EqualValues(t, 58000, flattened["cache_read"])
			assert.EqualValues(t, 4200, flattened["cache_write"])
			assert.EqualValues(t, 3000, flattened["cache_write_5m"])
			assert.EqualValues(t, 1200, flattened["cache_write_1h"])
			assert.EqualValues(t, 27424, flattened["latency_ms"])
			assert.EqualValues(t, 2108, flattened["first_ms"])
			assert.Equal(t, "msg_011ChcaLEFGt6SmUWlFf7roW", flattened["msg_id"])
			assert.Equal(t, "3a85d379", flattened["affinity_fp"])
			assert.EqualValues(t, 9, flattened["channel"])
			assert.Equal(t, "claude-b", flattened["model_name"])
			assert.NotContains(t, flattened, "other")
			assert.NotContains(t, flattened, "content")

			nonStream := slimItemsByRequestId(slimPage(t, GetSlimLogs, "limit=10"))["slim-3"]
			assert.EqualValues(t, 0, nonStream["first_ms"], "the -1000 sentinel is clamped to 0")
			assert.EqualValues(t, 0, nonStream["latency_ms"])

			assert.Equal(t, []string{"slim-1", "slim-2", "slim-4"}, slimRequestIds(slimPage(t, GetSlimLogs, "type=2&limit=10")))
			assert.Equal(t, []string{"slim-1", "slim-3", "slim-4"}, slimRequestIds(slimPage(t, GetSlimLogs, "group=g1&limit=10")))
			assert.Equal(t, []string{"slim-3"}, slimRequestIds(slimPage(t, GetSlimLogs, "group=g1&type=5&limit=10")))

			rejected := callLogHandler(t, GetSlimLogs, 3, common.RoleAdminUser, "limit=0")[0]
			assert.Equal(t, false, rejected["success"])
			assert.Equal(t, "limit must be between 1 and 2000", rejected["message"])
			assert.Equal(t, "limit must be between 1 and 2000", callLogHandler(t, GetSlimLogs, 3, common.RoleAdminUser, "limit=9999")[0]["message"])
			assert.Equal(t, "invalid since_id", callLogHandler(t, GetSlimLogs, 3, common.RoleAdminUser, "since_id=-1")[0]["message"])
			assert.Equal(t, "invalid since_id", callLogHandler(t, GetSlimLogs, 3, common.RoleAdminUser, "since_id=abc")[0]["message"])
			assert.Equal(t, "invalid since_created_at", callLogHandler(t, GetSlimLogs, 3, common.RoleAdminUser, "since_created_at=abc")[0]["message"])

			edge := callLogHandler(t, GetSlimLogMaxId, 3, common.RoleAdminUser, "")[0]
			require.Equal(t, true, edge["success"], edge["message"])
			edgeData := edge["data"].(map[string]any)
			assert.EqualValues(t, now-20, edgeData["max_created_at"])
			if tc.kind == "clickhouse" {
				assert.EqualValues(t, 0, edgeData["max_id"], "ClickHouse logs carry no auto-increment id")
			} else {
				all := slimPage(t, GetSlimLogs, "limit=10")
				newest := all["items"].([]any)[3].(map[string]any)
				assert.EqualValues(t, newest["id"], edgeData["max_id"])
			}
		})
	}
}

package model

// This file is a project-local addition (not upstream new-api code): the
// compact, id-cursor log feed used by external sync clients.

import (
	"math"
	"regexp"

	"github.com/QuantumNous/new-api/common"

	"github.com/tidwall/gjson"
)

// SlimLog is one row of the incremental log feed.
//
// Unlike Log it omits content, ip and other: other is the multi-kilobyte
// metadata blob, and the captured response body is customer conversation
// content that must not leave the gateway. Cache counters and tracing fields
// are read out of other with gjson and flattened here.
type SlimLog struct {
	Id               int    `json:"id"`
	RequestId        string `json:"request_id"`
	CreatedAt        int64  `json:"created_at"`
	Type             int    `json:"type"`
	Username         string `json:"username"`
	TokenName        string `json:"token_name"`
	ModelName        string `json:"model_name"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	UseTime          int    `json:"use_time"`
	IsStream         bool   `json:"is_stream"`
	ChannelId        int    `json:"channel"`
	Group            string `json:"group"`
	CacheRead        int64  `json:"cache_read"`
	CacheWrite       int64  `json:"cache_write"`
	CacheWrite5m     int64  `json:"cache_write_5m"`
	CacheWrite1h     int64  `json:"cache_write_1h"`
	LatencyMs        int    `json:"latency_ms"`
	FirstMs          int    `json:"first_ms"`
	MsgId            string `json:"msg_id"`
	AffinityFp       string `json:"affinity_fp"`
}

// SlimLogFilter selects one page of the feed. The cursor is exclusive; on
// databases with auto-increment ids SinceId is used, on ClickHouse (whose logs
// table defaults id to 0) SinceCreatedAt/SinceRequestId are used.
type SlimLogFilter struct {
	SinceId        int
	SinceCreatedAt int64
	SinceRequestId string
	Limit          int
	Type           int
	Group          string
}

const (
	slimLogDefaultLimit = 500
	slimLogMaxLimit     = 2000
)

// slimLogRow mirrors the selected columns; GORM maps it to snake_case names.
type slimLogRow struct {
	Id               int
	RequestId        string
	CreatedAt        int64
	Type             int
	Username         string
	TokenName        string
	ModelName        string
	PromptTokens     int
	CompletionTokens int
	UseTime          int
	IsStream         bool
	ChannelId        int
	Group            string
	Other            string
}

// GetSlimLogs returns the page after the cursor, oldest first, plus whether
// more rows follow. A full page costs one query: the limit asks for one row
// past the page size.
func GetSlimLogs(filter SlimLogFilter) ([]*SlimLog, bool, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = slimLogDefaultLimit
	}
	limit = min(limit, slimLogMaxLimit)

	clickhouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	tx := LOG_DB.Model(&Log{}).Select([]string{
		"id", "request_id", "created_at", "type", "username", "token_name",
		"model_name", "prompt_tokens", "completion_tokens", "use_time",
		"is_stream", "channel_id", "group", "other",
	})
	if clickhouse {
		// ClickHouse logs are ordered by (created_at, request_id); id stays 0.
		tx = tx.Where("created_at > ? OR (created_at = ? AND request_id > ?)",
			filter.SinceCreatedAt, filter.SinceCreatedAt, filter.SinceRequestId)
	} else {
		tx = tx.Where("id > ?", filter.SinceId)
	}
	if filter.Type > 0 {
		tx = tx.Where(map[string]any{"type": filter.Type})
	}
	if filter.Group != "" {
		// A map condition lets GORM quote the reserved word per dialect.
		tx = tx.Where(map[string]any{"group": filter.Group})
	}

	order := "id asc"
	if clickhouse {
		order = "created_at asc, request_id asc"
	}
	var rows []slimLogRow
	if err := tx.Order(order).Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	out := make([]*SlimLog, 0, len(rows))
	for _, r := range rows {
		s := &SlimLog{
			Id:               r.Id,
			RequestId:        r.RequestId,
			CreatedAt:        r.CreatedAt,
			Type:             r.Type,
			Username:         r.Username,
			TokenName:        r.TokenName,
			ModelName:        r.ModelName,
			PromptTokens:     r.PromptTokens,
			CompletionTokens: r.CompletionTokens,
			UseTime:          r.UseTime,
			IsStream:         r.IsStream,
			ChannelId:        r.ChannelId,
			Group:            r.Group,
		}
		if r.Other != "" {
			parseSlimLogOther(s, r.Other)
		}
		out = append(out, s)
	}
	return out, hasMore, nil
}

// slimMsgIdRe extracts the Claude reply id from the captured SSE body.
var slimMsgIdRe = regexp.MustCompile(`"id"\s*:\s*"(msg_[A-Za-z0-9]{10,})"`)

// parseSlimLogOther fills the flattened cache and tracing fields. gjson reads
// only the requested keys, so the log blob is never fully unmarshaled.
func parseSlimLogOther(s *SlimLog, other string) {
	s.CacheRead = gjson.Get(other, "cache_tokens").Int()
	s.CacheWrite = gjson.Get(other, "cache_creation_tokens").Int()
	s.CacheWrite5m = gjson.Get(other, "cache_creation_tokens_5m").Int()
	s.CacheWrite1h = gjson.Get(other, "cache_creation_tokens_1h").Int()
	if s.CacheWrite == 0 {
		// Older rows only carry the normalized total.
		s.CacheWrite = gjson.Get(other, "cache_write_tokens").Int()
	}

	s.AffinityFp = gjson.Get(other, "admin_info.channel_affinity.key_fp").String()

	// use_time is whole seconds; upstream_duration plus the gateway overhead
	// millis is the precise figure.
	if dur := gjson.Get(other, "upstream_duration").Float(); dur > 0 {
		s.LatencyMs = int(math.Round(dur*1000)) + int(gjson.Get(other, "gateway_overhead").Int())
	}

	// Non-streaming requests record frt as the -1000 sentinel.
	if frt := int(gjson.Get(other, "frt").Int()); frt > 0 {
		s.FirstMs = frt
	}

	if body := gjson.Get(other, "root_info.response_body").String(); body != "" {
		if m := slimMsgIdRe.FindStringSubmatch(body); len(m) > 1 {
			s.MsgId = m[1]
		}
	}
}

// MaxLogCursor returns the newest row position so a fresh client can start at
// the live edge instead of replaying history. One query serves every log
// database: ClickHouse reports no id (its logs default it to 0) but still the
// newest created_at.
func MaxLogCursor() (maxId int, maxCreatedAt int64, err error) {
	var id, createdAt int64
	row := LOG_DB.Model(&Log{}).
		Select("COALESCE(MAX(id), 0) AS max_id, COALESCE(MAX(created_at), 0) AS max_created_at").
		Row()
	if err := row.Scan(&id, &createdAt); err != nil {
		return 0, 0, err
	}
	return int(id), createdAt, nil
}

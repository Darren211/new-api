package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

const TraceRetentionDays = 30

// TraceText uses unbounded text on every supported primary database.
type TraceText string

func (TraceText) GormDataType() string { return "text" }
func (TraceText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "longtext"
	}
	return "text"
}

type RequestTrace struct {
	ID           int64  `json:"id"`
	RequestID    string `json:"request_id" gorm:"type:varchar(64);uniqueIndex"`
	StartedAt    int64  `json:"started_at" gorm:"index;index:idx_trace_user_time,priority:2;index:idx_trace_model_time,priority:2"`
	FinishedAt   int64  `json:"finished_at"`
	UserID       int    `json:"user_id" gorm:"index:idx_trace_user_time,priority:1"`
	Username     string `json:"username" gorm:"type:varchar(128)"`
	TokenName    string `json:"token_name" gorm:"type:varchar(255)"`
	ModelName    string `json:"model_name" gorm:"type:varchar(255);index:idx_trace_model_time,priority:1"`
	Method       string `json:"method" gorm:"type:varchar(16)"`
	Path         string `json:"path" gorm:"type:text"`
	StatusCode   int    `json:"status_code"`
	AttemptCount int    `json:"attempt_count"`
	DurationMS   int64  `json:"duration_ms"`
}

type RequestTraceData struct {
	RequestID string `gorm:"type:varchar(64);primaryKey"`
	Payload   TraceText
}

// StoreRequestTrace commits the final result and all exchanges together. A
// repeated finalization with the same ID cannot add another denominator sample.
func StoreRequestTrace(ctx context.Context, trace *RequestTrace, payload []byte) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(trace)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return tx.Create(&RequestTraceData{RequestID: trace.RequestID, Payload: TraceText(payload)}).Error
	})
}

type RequestTraceFilter struct {
	StartTimestamp int64  `json:"start_timestamp"`
	EndTimestamp   int64  `json:"end_timestamp"`
	UserID         int    `json:"user_id"`
	Username       string `json:"username"`
	TokenName      string `json:"token_name"`
	ModelName      string `json:"model_name"`
	StatusCode     int    `json:"status_code"`
	Page           int    `json:"page"`
	PageSize       int    `json:"page_size"`
	GroupBy        string `json:"group_by"`
	SortOrder      string `json:"sort_order"`
}

func (f *RequestTraceFilter) Validate() error {
	if f.GroupBy == "" {
		f.GroupBy = "user_model"
	}
	if f.GroupBy != "user" && f.GroupBy != "model" && f.GroupBy != "user_model" {
		return errors.New("Invalid request parameters")
	}
	if f.SortOrder == "" {
		f.SortOrder = "desc"
	}
	if f.SortOrder != "asc" && f.SortOrder != "desc" {
		return errors.New("Invalid request parameters")
	}
	now := time.Now().Unix()
	if f.EndTimestamp == 0 {
		f.EndTimestamp = now + 1
	}
	if f.StartTimestamp == 0 {
		f.StartTimestamp = f.EndTimestamp - 86400
	}
	if f.StartTimestamp < 0 || f.EndTimestamp <= f.StartTimestamp || f.EndTimestamp-f.StartTimestamp > 62*86400 || f.EndTimestamp > now+60 || f.UserID < 0 || len(f.Username) > 128 || len(f.TokenName) > 255 || len(f.ModelName) > 255 || (f.StatusCode != 0 && (f.StatusCode < 100 || f.StatusCode > 599)) {
		return errors.New("Invalid request parameters")
	}
	if f.Page == 0 {
		f.Page = 1
	}
	if f.PageSize == 0 {
		f.PageSize = 20
	}
	if f.Page < 1 || f.Page > 10000 || f.PageSize < 1 || f.PageSize > 100 {
		return errors.New("Invalid request parameters")
	}
	return nil
}

func (f RequestTraceFilter) query(ctx context.Context) *gorm.DB {
	start := max(f.StartTimestamp, time.Now().AddDate(0, 0, -TraceRetentionDays).Unix())
	q := DB.WithContext(ctx).Model(&RequestTrace{}).Where("started_at >= ? AND started_at < ?", start, f.EndTimestamp)
	if f.UserID != 0 {
		q = q.Where("user_id = ?", f.UserID)
	}
	if f.Username != "" {
		q = q.Where("username = ?", f.Username)
	}
	if f.TokenName != "" {
		q = q.Where("token_name = ?", f.TokenName)
	}
	if f.ModelName != "" {
		q = q.Where("model_name = ?", f.ModelName)
	}
	return q
}

type RequestTraceCounts struct {
	Total     int64   `json:"total"`
	Errors    int64   `json:"errors"`
	ErrorRate float64 `json:"error_rate"`
}

type RequestTraceGroup struct {
	UserID    int    `json:"user_id"`
	Username  string `json:"username"`
	ModelName string `json:"model_name"`
	RequestTraceCounts
}

type RequestTraceStatus struct {
	StatusCode int   `json:"status_code"`
	Count      int64 `json:"count"`
}

type RequestTraceStats struct {
	RequestTraceCounts
	Groups          []RequestTraceGroup  `json:"groups"`
	Statuses        []RequestTraceStatus `json:"statuses"`
	GroupsTruncated bool                 `json:"groups_truncated"`
	Models          []string             `json:"models"`
	Users           []string             `json:"users"`
	Tokens          []string             `json:"tokens"`
}

func GetRequestTraceStats(ctx context.Context, f RequestTraceFilter) (*RequestTraceStats, error) {
	result := &RequestTraceStats{Groups: []RequestTraceGroup{}, Statuses: []RequestTraceStatus{}}
	// A final HTTP 4xx/5xx, including local validation and policy rejection,
	// counts as an error. Attempts never enter this query. Status selection is
	// intentionally applied only to the drill-down list, never its denominator.
	counts := "COUNT(*) AS total, COALESCE(SUM(CASE WHEN status_code >= 400 THEN 1 ELSE 0 END), 0) AS errors"
	if err := f.query(ctx).Select(counts).Scan(&result.RequestTraceCounts).Error; err != nil {
		return nil, err
	}
	if result.Total > 0 {
		result.ErrorRate = float64(result.Errors) / float64(result.Total)
	}
	groupColumns, order := "user_id, model_name", "errors DESC, user_id ASC, model_name ASC"
	switch f.GroupBy {
	case "user":
		groupColumns, order = "user_id", "errors DESC, user_id ASC"
	case "model":
		groupColumns, order = "model_name", "errors DESC, model_name ASC"
	}
	if err := f.query(ctx).Select(groupColumns + ", MAX(username) AS username, " + counts).Group(groupColumns).Order(order).Limit(501).Scan(&result.Groups).Error; err != nil {
		return nil, err
	}
	if len(result.Groups) > 500 {
		result.GroupsTruncated = true
		result.Groups = result.Groups[:500]
	}
	for i := range result.Groups {
		if result.Groups[i].Total > 0 {
			result.Groups[i].ErrorRate = float64(result.Groups[i].Errors) / float64(result.Groups[i].Total)
		}
	}
	if err := f.query(ctx).Select("status_code, COUNT(*) AS count").Group("status_code").Order("status_code ASC").Scan(&result.Statuses).Error; err != nil {
		return nil, err
	}
	optionsFilter := f
	optionsFilter.UserID, optionsFilter.Username, optionsFilter.ModelName, optionsFilter.TokenName = 0, "", "", ""
	if err := optionsFilter.query(ctx).Distinct("username").Where("username <> ?", "").Order("username ASC").Pluck("username", &result.Users).Error; err != nil {
		return nil, err
	}
	if err := optionsFilter.query(ctx).Distinct("token_name").Where("token_name <> ?", "").Order("token_name ASC").Pluck("token_name", &result.Tokens).Error; err != nil {
		return nil, err
	}
	if err := optionsFilter.query(ctx).Distinct("model_name").Where("model_name <> ?", "").Order("model_name ASC").Pluck("model_name", &result.Models).Error; err != nil {
		return nil, err
	}
	return result, nil
}

type RequestTraceListItem struct {
	RequestTrace
	Platform      string `json:"platform" gorm:"-"`
	ClientIP      string `json:"client_ip" gorm:"-"`
	ResponseBody  string `json:"response_body" gorm:"-"`
	ResponseState string `json:"response_state" gorm:"-"`
}

func GetRequestTraces(ctx context.Context, f RequestTraceFilter) ([]RequestTraceListItem, int64, error) {
	q := f.query(ctx)
	if f.StatusCode != 0 {
		q = q.Where("status_code = ?", f.StatusCode)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	order := "started_at DESC, id DESC"
	if f.SortOrder == "asc" {
		order = "started_at ASC, id ASC"
	}
	rows := []RequestTraceListItem{}
	if err := q.Order(order).Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 {
		return rows, total, nil
	}
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].RequestID
	}
	var payloads []RequestTraceData
	if err := DB.WithContext(ctx).Where("request_id IN ?", ids).Find(&payloads).Error; err != nil {
		return nil, 0, err
	}
	details := make(map[string]requesttrace.Data, len(payloads))
	for _, payload := range payloads {
		var data requesttrace.Data
		if err := common.UnmarshalJsonStr(string(payload.Payload), &data); err != nil {
			return nil, 0, err
		}
		details[payload.RequestID] = data
	}
	for i := range rows {
		data := details[rows[i].RequestID]
		rows[i].Platform = data.Metadata.Platform
		rows[i].ClientIP = data.Metadata.ClientIP
		if rows[i].TokenName == "" {
			rows[i].TokenName = data.Metadata.TokenName
		}
		rows[i].ResponseBody = data.ClientResponse.Body
		rows[i].ResponseState = data.ClientResponse.State
	}
	return rows, total, nil
}

func GetRequestTrace(ctx context.Context, id string) (*RequestTrace, string, error) {
	var trace RequestTrace
	err := DB.WithContext(ctx).Where("request_id = ? AND started_at >= ?", id, time.Now().AddDate(0, 0, -TraceRetentionDays).Unix()).First(&trace).Error
	if err != nil {
		return nil, "", err
	}
	var data RequestTraceData
	err = DB.WithContext(ctx).Where("request_id = ?", id).First(&data).Error
	return &trace, string(data.Payload), err
}

// PurgeExpiredRequestTraces deletes bounded batches in separate transactions so a
// separately configured log database, including ClickHouse, is unaffected.
func PurgeExpiredRequestTraces(ctx context.Context) error {
	for {
		var deleted int
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var ids []string
			if err := tx.Model(&RequestTrace{}).Where("started_at < ?", common.GetTimestamp()-TraceRetentionDays*86400).Order("id").Limit(100).Pluck("request_id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			deleted = len(ids)
			if err := tx.Where("request_id IN ?", ids).Delete(&RequestTraceData{}).Error; err != nil {
				return err
			}
			return tx.Where("request_id IN ?", ids).Delete(&RequestTrace{}).Error
		})
		if err != nil {
			return err
		}
		if deleted < 100 {
			return nil
		}
	}
}

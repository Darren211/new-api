package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetRequestTraceStats(c *gin.Context) {
	var filter model.RequestTraceFilter
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	body, readErr := io.ReadAll(c.Request.Body)
	if c.Request.URL.RawQuery != "" || readErr != nil || common.Unmarshal(body, &filter) != nil || filter.Validate() != nil {
		common.ApiErrorT(c, "Invalid request parameters")
		return
	}
	result, err := model.GetRequestTraceStats(c.Request.Context(), filter)
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	common.ApiSuccess(c, result)
}

func GetRequestTraces(c *gin.Context) {
	var filter model.RequestTraceFilter
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	body, readErr := io.ReadAll(c.Request.Body)
	if c.Request.URL.RawQuery != "" || readErr != nil || common.Unmarshal(body, &filter) != nil || filter.Validate() != nil {
		common.ApiErrorT(c, "Invalid request parameters")
		return
	}
	rows, total, err := model.GetRequestTraces(c.Request.Context(), filter)
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "total": total, "page": filter.Page, "page_size": filter.PageSize})
}

func GetRequestTraceDetail(c *gin.Context) {
	var body struct {
		RequestID string `json:"request_id"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	payloadBody, readErr := io.ReadAll(c.Request.Body)
	if c.Request.URL.RawQuery != "" || readErr != nil || common.Unmarshal(payloadBody, &body) != nil || len(body.RequestID) == 0 || len(body.RequestID) > 64 {
		common.ApiErrorT(c, "Invalid request parameters")
		return
	}
	row, payload, err := model.GetRequestTrace(c.Request.Context(), body.RequestID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.Status(http.StatusNotFound)
		return
	}
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	var detail any
	if common.UnmarshalJsonStr(payload, &detail) != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	common.ApiSuccess(c, gin.H{"request": row, "trace": detail})
}

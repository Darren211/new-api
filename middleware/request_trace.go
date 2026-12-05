package middleware

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type traceResponseWriter struct {
	gin.ResponseWriter
	trace *requesttrace.Trace
}

func (w *traceResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.trace.WriteResponse(p[:n], err)
	return n, err
}

func (w *traceResponseWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

// RequestTrace runs outside recovery so the captured response includes the
// actual panic response too. Only authenticated HTTP inference is persisted.
func RequestTrace(traceWriter *service.RequestTraceWriter) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if os.Getenv("REQUEST_TRACE_ENABLED") == "false" || c.Request.Method != http.MethodPost || !(strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1beta/") || path == "/pg/chat/completions") {
			c.Next()
			return
		}
		started := time.Now()
		clientContentLength := c.Request.ContentLength
		trace := requesttrace.New(c.Request.Header, os.Getenv("REQUEST_TRACE_BODY_ENABLED") == "true")
		c.Request = c.Request.WithContext(requesttrace.WithTrace(c.Request.Context(), trace))
		c.Request.Body = trace.CaptureRequest(c.Request.Body)
		writer := &traceResponseWriter{ResponseWriter: c.Writer, trace: trace}
		c.Writer = writer
		c.Next()
		if c.GetInt("id") == 0 {
			return
		}
		trace.Finish(writer.Header())
		data := trace.Data()
		data.Metadata = requesttrace.Metadata{Platform: common.GetContextKeyString(c, constant.ContextKeyChannelName), TokenName: c.GetString("token_name"), ClientIP: c.ClientIP()}
		if clientContentLength > data.ClientRequest.Bytes && data.ClientRequest.State != "disabled" {
			data.ClientRequest.State = "incomplete"
			data.ClientRequest.Body = ""
		}
		modelName := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
		if modelName == "" {
			modelName = gjson.Get(data.ClientRequest.Body, "model").String()
		}
		if len(modelName) > 255 {
			modelName = ""
		}
		row := model.RequestTrace{RequestID: c.GetString(common.RequestIdKey), StartedAt: started.Unix(), FinishedAt: time.Now().Unix(), UserID: c.GetInt("id"), Username: c.GetString("username"), TokenName: c.GetString("token_name"), ModelName: modelName, Method: c.Request.Method, Path: c.FullPath(), StatusCode: writer.Status(), AttemptCount: data.AttemptCount, DurationMS: time.Since(started).Milliseconds()}
		payload, err := common.Marshal(data)
		if err != nil {
			common.SysError("request trace persistence failed (request_id=" + row.RequestID + ")")
			return
		}
		traceWriter.Enqueue(row, payload)
	}
}

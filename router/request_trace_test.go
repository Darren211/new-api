package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/mockupstream"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func newRequestTraceMiddleware(t *testing.T) gin.HandlerFunc {
	t.Helper()
	writer := service.NewRequestTraceWriter()
	t.Cleanup(func() { require.NoError(t, writer.Shutdown(context.Background())) })
	return middleware.RequestTrace(writer)
}

func getPersistedRequestTrace(t *testing.T, id string) (*model.RequestTrace, string, error) {
	t.Helper()
	var row *model.RequestTrace
	var payload string
	var err error
	require.Eventually(t, func() bool {
		row, payload, err = model.GetRequestTrace(t.Context(), id)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	return row, payload, err
}

func TestRequestTraceRelayFinalOutcome(t *testing.T) {
	t.Setenv("REQUEST_TRACE_ENABLED", "true")
	t.Setenv("REQUEST_TRACE_BODY_ENABLED", "true")
	h := newRelayHarness(t, middleware.RequestId(), newRequestTraceMiddleware(t), middleware.PanicRecover())
	require.NoError(t, model.DB.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}))
	upstream := httptest.NewServer(&mockupstream.Server{})
	t.Cleanup(upstream.Close)
	channel := h.newChannel(constant.ChannelTypeOpenAI, "upstream-secret")
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	previousRetry, previousAutoDisable := common.RetryTimes, common.AutomaticDisableChannelEnabled
	common.RetryTimes, common.AutomaticDisableChannelEnabled = 1, false
	t.Cleanup(func() { common.RetryTimes, common.AutomaticDisableChannelEnabled = previousRetry, previousAutoDisable })
	upstreamCalls := 0
	for i := range 10 {
		sequence := "200"
		if i == 8 {
			sequence = "429,200"
		} else if i == 9 {
			sequence = "429,502"
		}
		body := strings.Replace(relayTestBody, "hello there", fmt.Sprintf("mock:acceptance-%d:%s", i+1, sequence), 1)
		result := h.post(t, "/v1/chat/completions", body)
		if i == 9 {
			require.Equal(t, 502, result.status, result.body)
		} else {
			require.Equal(t, 200, result.status, result.body)
		}
		row, payload, err := getPersistedRequestTrace(t, result.header.Get(common.RequestIdKey))
		require.NoError(t, err)
		assert.Equal(t, result.status, row.StatusCode)
		var data requesttrace.Data
		require.NoError(t, common.UnmarshalJsonStr(payload, &data))
		assert.JSONEq(t, body, data.ClientRequest.Body)
		assert.JSONEq(t, result.body, data.ClientResponse.Body)
		assert.NotContains(t, payload, relayTestToken)
		assert.NotContains(t, payload, "upstream-secret")
		if i >= 8 {
			require.Len(t, data.Attempts, 2)
			assert.Equal(t, 429, data.Attempts[0].StatusCode)
			assert.Equal(t, result.status, data.Attempts[1].StatusCode)
			assert.Equal(t, 1, data.Attempts[0].Number)
			assert.Equal(t, 2, data.Attempts[1].Number)
		} else {
			require.Len(t, data.Attempts, 1)
		}
		upstreamCalls += len(data.Attempts)
		assert.JSONEq(t, body, data.Attempts[0].Request.Body)
		filter := model.RequestTraceFilter{UserID: h.userID}
		require.NoError(t, filter.Validate())
		stats, err := model.GetRequestTraceStats(t.Context(), filter)
		require.NoError(t, err)
		assert.Equal(t, int64(i+1), stats.Total)
		if i == 9 {
			assert.Equal(t, int64(1), stats.Errors)
		} else {
			assert.Zero(t, stats.Errors)
		}
	}
	assert.Equal(t, 12, upstreamCalls)
	filter := model.RequestTraceFilter{UserID: h.userID, ModelName: relayTestModel, StatusCode: 502}
	require.NoError(t, filter.Validate())
	stats, err := model.GetRequestTraceStats(t.Context(), filter)
	require.NoError(t, err)
	assert.Equal(t, int64(10), stats.Total)
	assert.Equal(t, int64(1), stats.Errors)
	assert.Equal(t, 0.1, stats.ErrorRate)
	assert.Equal(t, []model.RequestTraceStatus{{StatusCode: 200, Count: 9}, {StatusCode: 502, Count: 1}}, stats.Statuses)
	rows, total, err := model.GetRequestTraces(t.Context(), filter)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	row, body, err := getPersistedRequestTrace(t, rows[0].RequestID)
	require.NoError(t, err)
	row.ID = 0
	require.NoError(t, model.StoreRequestTrace(t.Context(), row, []byte(body)))
	stats, err = model.GetRequestTraceStats(t.Context(), filter)
	require.NoError(t, err)
	assert.Equal(t, int64(10), stats.Total)
}

func TestRequestTraceMockRetryRequiresGateway(t *testing.T) {
	t.Setenv("REQUEST_TRACE_ENABLED", "true")
	t.Setenv("REQUEST_TRACE_BODY_ENABLED", "true")
	h := newRelayHarness(t, middleware.RequestId(), newRequestTraceMiddleware(t), middleware.PanicRecover())
	require.NoError(t, model.DB.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}))
	upstream := httptest.NewServer(&mockupstream.Server{})
	t.Cleanup(upstream.Close)
	channel := h.newChannel(constant.ChannelTypeOpenAI, "mock-key")
	channel.BaseURL = &upstream.URL
	h.install(t, channel)
	previousRetry, previousDisable := common.RetryTimes, common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = false
	t.Cleanup(func() { common.RetryTimes, common.AutomaticDisableChannelEnabled = previousRetry, previousDisable })
	for _, tc := range []struct {
		retries, status int
	}{
		{0, http.StatusTooManyRequests},
		{1, http.StatusOK},
	} {
		common.RetryTimes = tc.retries
		body := strings.Replace(relayTestBody, "hello there", fmt.Sprintf("mock:retry-%d:429,200", tc.retries), 1)
		result := h.post(t, "/v1/chat/completions", body)
		require.Equal(t, tc.status, result.status, result.body)
		_, payload, err := getPersistedRequestTrace(t, result.header.Get(common.RequestIdKey))
		require.NoError(t, err)
		var data requesttrace.Data
		require.NoError(t, common.UnmarshalJsonStr(payload, &data))
		require.Len(t, data.Attempts, tc.retries+1)
		assert.Equal(t, 429, data.Attempts[0].StatusCode)
		if tc.retries == 1 {
			assert.Equal(t, 200, data.Attempts[1].StatusCode)
		}
	}
}

func TestRequestTraceMockUpstreamFaults(t *testing.T) {
	t.Run("timeout cancellation advances only its own scenario", func(t *testing.T) {
		server := &mockupstream.Server{TimeoutDelay: time.Hour}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		body := `{"model":"gpt-4o-mini","user":"mock:cancel:timeout,200"}`
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		assert.Empty(t, response.Body.String())
		for _, tc := range []struct {
			user   string
			status int
		}{
			{"mock:other:429,200", 429},
			{"mock:cancel:timeout,200", 200},
			{"mock:other:429,200", 200},
			{"mock:other:429,200", 200},
			{"mock:other:502", 409},
			{"mock:invalid:stream-disconnect", 400},
		} {
			response := httptest.NewRecorder()
			body := fmt.Sprintf(`{"model":"gpt-4o-mini","user":%q}`, tc.user)
			server.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
			assert.Equal(t, tc.status, response.Code, tc.user)
			assert.Empty(t, response.Header().Get("X-Mock-Attempt"))
		}
	})
	upstream := httptest.NewServer(&mockupstream.Server{})
	t.Cleanup(upstream.Close)
	for _, tc := range []struct {
		action string
		stream bool
		status int
	}{
		{"disconnect", false, 0},
		{"stream-disconnect", true, 200},
		{"200", true, 200},
	} {
		t.Run(tc.action, func(t *testing.T) {
			trace := requesttrace.New(http.Header{}, true)
			client := &http.Client{Transport: requesttrace.Transport{Base: http.DefaultTransport, Trace: trace, ChannelID: 1}}
			body := fmt.Sprintf(`{"model":"gpt-4o-mini","user":"mock:%s:%s","stream":%t}`, tc.action, tc.action, tc.stream)
			response, err := client.Post(upstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
			if tc.action == "disconnect" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				received, readErr := io.ReadAll(response.Body)
				require.NoError(t, response.Body.Close())
				assert.Contains(t, string(received), "mock response")
				if tc.action == "stream-disconnect" {
					require.Error(t, readErr)
					assert.NotContains(t, string(received), "[DONE]")
				} else {
					require.NoError(t, readErr)
					assert.Contains(t, string(received), "[DONE]")
				}
			}
			data := trace.Data()
			require.Len(t, data.Attempts, 1)
			assert.Equal(t, tc.status, data.Attempts[0].StatusCode)
			if tc.action == "stream-disconnect" {
				assert.Equal(t, "incomplete", data.Attempts[0].Response.State)
			}
		})
	}
}

func TestRequestTraceAuthorization(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}, &model.UserSession{}, &model.AuthFlow{}, &model.Option{}, &model.UserAccessToken{}, &model.AuditLog{}))
	secret := common.SessionSecret
	secure := common.SessionCookieSecure
	common.SessionSecret = "trace-test-signing-key"
	common.SessionCookieSecure = true
	t.Cleanup(func() { common.SessionSecret = secret; common.SessionCookieSecure = secure })
	engine := gin.New()
	registerRequestTraceRoutes(engine.Group("/api"))
	private := model.RequestTrace{RequestID: "private-trace", StartedAt: time.Now().Unix(), UserID: 99, StatusCode: 200}
	require.NoError(t, model.StoreRequestTrace(t.Context(), &private, []byte(`{"client_request":{"body":"private conversation"}}`)))
	for _, tc := range []struct {
		name   string
		role   int
		origin string
		revoke bool
		want   int
	}{
		{"anonymous", 0, "https://console.test", false, 401},
		{"member", common.RoleCommonUser, "https://console.test", false, 403},
		{"admin", common.RoleAdminUser, "https://console.test", false, 200},
		{"root", common.RoleRootUser, "https://console.test", false, 200},
		{"cross-origin", common.RoleAdminUser, "https://attacker.test", false, 403},
		{"revoked", common.RoleAdminUser, "https://console.test", true, 401},
		{"expired", common.RoleAdminUser, "https://console.test", false, 401},
		{"tampered", common.RoleAdminUser, "https://console.test", false, 401},
		{"pat", common.RoleAdminUser, "https://console.test", false, 403},
		{"demoted", common.RoleAdminUser, "https://console.test", false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access := ""
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
				require.NoError(t, model.DB.Create(&user).Error)
				bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "trace-tests")
				require.NoError(t, err)
				access = bundle.AccessToken
				if tc.revoke {
					require.NoError(t, model.DB.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Update("status", model.UserSessionStatusRevoked).Error)
				}
				switch tc.name {
				case "expired":
					require.NoError(t, model.DB.Model(&model.UserSession{}).Where("user_id = ?", user.Id).Update("expires_at", time.Now().Unix()-1).Error)
				case "tampered":
					access += "invalid"
				case "demoted":
					require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("role", common.RoleCommonUser).Error)
				case "pat":
					access = model.AccessTokenPrefix + strings.Repeat("a", 43)
					token := model.UserAccessToken{Name: "trace token", TokenHash: model.AccessTokenFingerprint(access), TokenHint: model.AccessTokenHint(access)}
					require.NoError(t, token.SetScopes([]string{"log:read"}))
					require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				}
			}
			for _, path := range []string{"/api/trace/stats", "/api/trace/requests", "/api/trace/detail"} {
				request := httptest.NewRequest("POST", "https://console.test"+path, strings.NewReader(`{"request_id":"private-trace"}`))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Origin", tc.origin)
				if access != "" {
					request.Header.Set("Authorization", "Bearer "+access)
				}
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)
				want := tc.want
				assert.Equal(t, want, response.Code, response.Body.String())
				if want != 200 {
					assert.NotContains(t, response.Body.String(), "client_request")
					assert.NotContains(t, response.Body.String(), "private conversation")
				} else if strings.HasSuffix(path, "/detail") {
					assert.Contains(t, response.Body.String(), "private conversation")
				}
			}
			if tc.name != "admin" {
				return
			}
			for _, invalid := range []struct{ query, body string }{
				{"?user_id=99", `{}`},
				{"", `{`},
				{"", `{} {}`},
				{"", `{"page_size":101}`},
				{"", `{"start_timestamp":2,"end_timestamp":1}`},
				{"", `{"start_timestamp":1,"end_timestamp":5443202}`},
				{"", `{"group_by":"untrusted SQL"}`},
				{"", `{"model_name":"` + strings.Repeat("x", 9000) + `"}`},
			} {
				request := httptest.NewRequest("POST", "https://console.test/api/trace/stats"+invalid.query, strings.NewReader(invalid.body))
				request.Header.Set("Authorization", "Bearer "+access)
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)
				assert.Contains(t, response.Body.String(), `"success":false`)
				assert.NotContains(t, response.Body.String(), "private conversation")
			}
		})
	}
}

func TestRequestTraceFailuresAndStreaming(t *testing.T) {
	t.Setenv("REQUEST_TRACE_ENABLED", "true")
	t.Setenv("REQUEST_TRACE_BODY_ENABLED", "true")
	h := newRelayHarness(t, middleware.RequestId(), newRequestTraceMiddleware(t), middleware.PanicRecover())
	require.NoError(t, model.DB.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}))
	h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "upstream-secret"))
	result := h.post(t, "/v1/chat/completions", strings.TrimSuffix(relayTestBody, "}")+`,"stream":true}`)
	require.Equal(t, 200, result.status, result.body)
	_, payload, err := getPersistedRequestTrace(t, result.header.Get(common.RequestIdKey))
	require.NoError(t, err)
	var data requesttrace.Data
	require.NoError(t, common.UnmarshalJsonStr(payload, &data))
	require.Len(t, data.Attempts, 1)
	assert.Equal(t, chatStream, data.Attempts[0].Response.Body)
	assert.Equal(t, result.body, data.ClientResponse.Body)
	assert.Contains(t, data.ClientResponse.Body, "[DONE]")

	result = h.post(t, "/v1/chat/completions", `{`)
	require.Equal(t, 400, result.status, result.body)
	_, payload, err = getPersistedRequestTrace(t, result.header.Get(common.RequestIdKey))
	require.NoError(t, err)
	require.NoError(t, common.UnmarshalJsonStr(payload, &data))
	assert.Empty(t, data.Attempts)
	assert.JSONEq(t, result.body, data.ClientResponse.Body)

	engine := gin.New()
	engine.Use(middleware.RequestId(), newRequestTraceMiddleware(t), middleware.PanicRecover())
	engine.POST("/v1/panic", func(c *gin.Context) { c.Set("id", h.userID); panic("test failure") })
	engine.POST("/v1/rejected", func(c *gin.Context) { c.Set("id", h.userID); c.JSON(403, gin.H{"error": "local rejection"}) })
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest("POST", "/v1/panic", nil))
	require.Equal(t, 500, response.Code)
	row, payload, err := getPersistedRequestTrace(t, response.Header().Get(common.RequestIdKey))
	require.NoError(t, err)
	assert.Equal(t, 500, row.StatusCode)
	require.NoError(t, common.UnmarshalJsonStr(payload, &data))
	assert.JSONEq(t, response.Body.String(), data.ClientResponse.Body)
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest("POST", "/v1/rejected", strings.NewReader(relayTestBody)))
	_, payload, err = getPersistedRequestTrace(t, response.Header().Get(common.RequestIdKey))
	require.NoError(t, err)
	require.NoError(t, common.UnmarshalJsonStr(payload, &data))
	assert.Equal(t, "incomplete", data.ClientRequest.State)
	assert.Empty(t, data.ClientRequest.Body)
	trace := requesttrace.New(http.Header{}, true)
	trace.WriteResponse([]byte(`{}`), io.ErrClosedPipe)
	assert.Equal(t, "incomplete", trace.Data().ClientResponse.State)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unreachable" {
			conn, _, hijackErr := w.(http.Hijacker).Hijack()
			if hijackErr == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(upstream.Close)
	for _, path := range []string{"/unreachable", "/partial"} {
		trace := requesttrace.New(http.Header{}, true)
		client := &http.Client{Transport: requesttrace.Transport{Base: http.DefaultTransport, Trace: trace, ChannelID: 1}}
		resp, requestErr := client.Post(upstream.URL+path+"?api_key=query-secret", "application/json", strings.NewReader(`{}`))
		if path == "/unreachable" {
			require.Error(t, requestErr)
		} else {
			require.NoError(t, requestErr)
			_, readErr := io.ReadAll(resp.Body)
			require.Error(t, readErr)
			require.NoError(t, resp.Body.Close())
		}
		captured := trace.Data()
		require.Len(t, captured.Attempts, 1)
		assert.NotContains(t, captured.Attempts[0].URL, "query-secret")
		if path == "/unreachable" {
			assert.Equal(t, "upstream transport failed", captured.Attempts[0].Error)
			assert.Zero(t, captured.Attempts[0].StatusCode)
		} else {
			assert.Equal(t, "incomplete", captured.Attempts[0].Response.State)
			assert.Empty(t, captured.Attempts[0].Response.Body)
		}
	}
}

func TestRequestTraceBodyLimitsAndStreaming(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, body, state string
		enabled                        bool
	}{
		{"json", "application/json", `{"n":0,"secret":"hidden","nested":{"api_key":"hidden"}}`, "complete", true},
		{"numeric", "application/json", ` {"id":9007199254740993,"n":0,"enabled":false} `, "complete", true},
		{"stream-original", "text/event-stream", "data: {\"delta\":\"hello\"}\r\n\r\ndata: [DONE]\r\n\r\n", "complete", true},
		{"stream", "text/event-stream", "data: {\"delta\":\"hello\",\"api_key\":\"hidden\"}\n\ndata: [DONE]\n\n", "complete", true},
		{"oversize", "application/json", `{"message":"` + strings.Repeat("x", requesttrace.BodyLimit) + `"}`, "truncated", true},
		{"multipart", "multipart/form-data", "hidden binary data", "unsupported", true},
		{"disabled", "application/json", `{"secret":"hidden"}`, "disabled", false},
		{"invalid", "application/json", `{"api_key":"hidden`, "unsupported", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := requesttrace.New(http.Header{"Content-Type": {tc.contentType}, "Authorization": {"Bearer auth-secret"}}, tc.enabled)
			_, err := io.ReadAll(trace.CaptureRequest(io.NopCloser(strings.NewReader(tc.body))))
			require.NoError(t, err)
			trace.WriteResponse([]byte(tc.body), nil)
			trace.Finish(http.Header{"Content-Type": {tc.contentType}})
			data := trace.Data()
			assert.Equal(t, tc.state, data.ClientRequest.State)
			assert.Equal(t, tc.state, data.ClientResponse.State)
			assert.Equal(t, int64(len(tc.body)), data.ClientRequest.Bytes)
			payload, err := common.Marshal(data)
			require.NoError(t, err)
			assert.NotContains(t, string(payload), "hidden")
			assert.NotContains(t, string(payload), "auth-secret")
			if tc.name == "numeric" || tc.name == "stream-original" {
				assert.Equal(t, tc.body, data.ClientRequest.Body)
			}
		})
	}
}

func TestRequestTraceDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TRACE_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TRACE_TEST_MYSQL_DSN is not set")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TRACE_TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TRACE_TEST_POSTGRES_DSN is not set")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			var version string
			versionSQL := "SELECT version()"
			if dialect == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("%s version: %s", dialect, version)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previous := model.DB
			model.DB = db
			t.Cleanup(func() { model.DB = previous; require.NoError(t, sqlDB.Close()) })
			// A released-version database has no trace tables. Seed an existing
			// application record, then apply the additive migration twice.
			require.NoError(t, db.AutoMigrate(&model.Option{}))
			require.NoError(t, db.Where(&model.Option{Key: "trace-existing"}).FirstOrCreate(&model.Option{Key: "trace-existing", Value: "preserve"}).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}))
			}
			var option model.Option
			require.NoError(t, db.Where(&model.Option{Key: "trace-existing"}).First(&option).Error)
			assert.Equal(t, "preserve", option.Value)
			row := model.RequestTrace{RequestID: "matrix-trace", StartedAt: time.Now().Unix(), UserID: 7, Username: "operator", TokenName: "production", ModelName: "测试模型", StatusCode: 502, AttemptCount: 2}
			payload := []byte(`{"body":"` + strings.Repeat("内容", 30000) + `"}`)
			writer := service.NewRequestTraceWriter()
			require.True(t, writer.Enqueue(row, payload))
			require.NoError(t, writer.Shutdown(t.Context()))
			for range 2 {
				require.NoError(t, db.AutoMigrate(&model.RequestTrace{}, &model.RequestTraceData{}))
			}
			row.ID = 0
			require.NoError(t, model.StoreRequestTrace(t.Context(), &row, payload))
			filter := model.RequestTraceFilter{UserID: 7, Username: "operator", TokenName: "production", ModelName: "测试模型"}
			require.NoError(t, filter.Validate())
			stats, err := model.GetRequestTraceStats(t.Context(), filter)
			require.NoError(t, err)
			assert.Equal(t, int64(1), stats.Total)
			assert.Equal(t, float64(1), stats.ErrorRate)
			_, stored, err := getPersistedRequestTrace(t, row.RequestID)
			require.NoError(t, err)
			assert.Equal(t, string(payload), stored)
			require.NoError(t, model.StoreRequestTrace(t.Context(), &model.RequestTrace{RequestID: "second-model", StartedAt: row.StartedAt, UserID: 7, Username: "operator", TokenName: "test key", ModelName: "second", StatusCode: 200}, []byte(`{"metadata":{"platform":"test provider","token_name":"test key","client_ip":"192.0.2.1"},"client_response":{"body":"redacted error","state":"complete"}}`)))
			filter.ModelName, filter.GroupBy, filter.TokenName = "", "user", ""
			stats, err = model.GetRequestTraceStats(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, stats.Groups, 1)
			assert.Equal(t, int64(2), stats.Groups[0].Total)
			assert.Equal(t, 0.5, stats.Groups[0].ErrorRate)
			for _, direction := range []string{"asc", "desc"} {
				filter.SortOrder, filter.PageSize = direction, 1
				rows, total, err := model.GetRequestTraces(t.Context(), filter)
				require.NoError(t, err)
				assert.Equal(t, int64(2), total)
				require.Len(t, rows, 1)
				expected := "matrix-trace"
				if direction == "desc" {
					expected = "second-model"
				}
				assert.Equal(t, expected, rows[0].RequestID)
				if direction == "desc" {
					assert.Equal(t, "test provider", rows[0].Platform)
					assert.Equal(t, "test key", rows[0].TokenName)
					assert.Equal(t, "192.0.2.1", rows[0].ClientIP)
					assert.Equal(t, "redacted error", rows[0].ResponseBody)
				}
			}
			assert.ElementsMatch(t, []string{"测试模型", "second"}, stats.Models)

			filter.Username, filter.TokenName, filter.StatusCode = "operator", "production", 502
			rows, total, err := model.GetRequestTraces(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, int64(1), total)
			assert.Equal(t, "matrix-trace", rows[0].RequestID)
			filter.TokenName = "missing"
			rows, total, err = model.GetRequestTraces(t.Context(), filter)
			require.NoError(t, err)
			assert.Empty(t, rows)
			assert.Zero(t, total)
			filter.Username, filter.TokenName, filter.StatusCode = "", "", 0
			filter.GroupBy = "user_model"
			grouped, err := model.GetRequestTraceStats(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, grouped.Groups, 2)
			assert.Equal(t, "operator", grouped.Groups[0].Username)
			assert.Equal(t, []model.RequestTraceStatus{{StatusCode: 200, Count: 1}, {StatusCode: 502, Count: 1}}, grouped.Statuses)
			for _, days := range []int{14, 30, 62} {
				rangeFilter := filter
				rangeFilter.StartTimestamp = rangeFilter.EndTimestamp - int64(days)*86400
				require.NoError(t, rangeFilter.Validate())
				rangeStats, err := model.GetRequestTraceStats(t.Context(), rangeFilter)
				require.NoError(t, err)
				assert.Equal(t, int64(2), rangeStats.Total)
			}
			invalidRange := filter
			invalidRange.StartTimestamp = invalidRange.EndTimestamp - 63*86400
			require.Error(t, invalidRange.Validate())
			filter.GroupBy = "model"
			stats, err = model.GetRequestTraceStats(t.Context(), filter)
			require.NoError(t, err)
			assert.Len(t, stats.Groups, 2)
			now := time.Now()
			require.NoError(t, db.Model(&model.RequestTrace{}).Where("request_id = ?", "matrix-trace").Update("started_at", now.AddDate(0, 0, -29).Unix()).Error)
			require.NoError(t, db.Model(&model.RequestTrace{}).Where("request_id = ?", "second-model").Update("started_at", now.AddDate(0, 0, -31).Unix()).Error)
			retainedFilter := model.RequestTraceFilter{
				StartTimestamp: now.AddDate(0, 0, -30).Unix(),
				EndTimestamp:   now.Unix() + 1,
				UserID:         7,
			}
			require.NoError(t, retainedFilter.Validate())
			retainedStats, err := model.GetRequestTraceStats(t.Context(), retainedFilter)
			require.NoError(t, err)
			assert.Equal(t, int64(1), retainedStats.Total)
			_, _, err = model.GetRequestTrace(t.Context(), "matrix-trace")
			require.NoError(t, err)
			_, _, err = model.GetRequestTrace(t.Context(), "second-model")
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			require.NoError(t, model.PurgeExpiredRequestTraces(t.Context()))
			var summaryCount, payloadCount int64
			require.NoError(t, db.Model(&model.RequestTrace{}).Count(&summaryCount).Error)
			require.NoError(t, db.Model(&model.RequestTraceData{}).Count(&payloadCount).Error)
			assert.EqualValues(t, 1, summaryCount)
			assert.EqualValues(t, 1, payloadCount)
		})
	}
}

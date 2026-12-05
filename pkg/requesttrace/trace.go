// Package requesttrace captures bounded HTTP exchanges without changing relay behavior.
package requesttrace

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const MaxAttempts = 32
const BodyLimit = 64 * 1024
const traceLimit = 1024 * 1024

type contextKey struct{}

type Snapshot struct {
	Headers http.Header `json:"headers"`
	Body    string      `json:"body"`
	Bytes   int64       `json:"bytes"`
	State   string      `json:"state"`
}

type Attempt struct {
	Number     int      `json:"number"`
	ChannelID  int      `json:"channel_id"`
	Method     string   `json:"method"`
	URL        string   `json:"url"`
	StartedAt  int64    `json:"started_at"`
	DurationMS int64    `json:"duration_ms"`
	StatusCode int      `json:"status_code"`
	Error      string   `json:"error,omitempty"`
	Request    Snapshot `json:"request"`
	Response   Snapshot `json:"response"`
}

type Metadata struct {
	Platform  string `json:"platform"`
	TokenName string `json:"token_name"`
	ClientIP  string `json:"client_ip"`
}

type Data struct {
	Metadata          Metadata  `json:"metadata"`
	ClientRequest     Snapshot  `json:"client_request"`
	ClientResponse    Snapshot  `json:"client_response"`
	Attempts          []Attempt `json:"attempts"`
	AttemptsTruncated bool      `json:"attempts_truncated"`
	AttemptCount      int       `json:"attempt_count"`
}

type buffer struct {
	data       []byte
	size       int64
	readFailed bool
}

type exchange struct {
	meta           Attempt
	request        buffer
	response       buffer
	requestHeader  http.Header
	responseHeader http.Header
	started        time.Time
}

type Trace struct {
	mu                sync.Mutex
	request           buffer
	response          buffer
	requestHeader     http.Header
	responseHeader    http.Header
	attempts          []*exchange
	secrets           []string
	budget            int
	attemptsTruncated bool
	attemptCount      int
	bodies            bool
}

func New(header http.Header, bodies bool) *Trace {
	t := &Trace{requestHeader: header.Clone(), budget: traceLimit, bodies: bodies}
	t.addSecrets(header)
	return t
}

func WithTrace(ctx context.Context, trace *Trace) context.Context {
	return context.WithValue(ctx, contextKey{}, trace)
}

func FromContext(ctx context.Context) *Trace {
	t, _ := ctx.Value(contextKey{}).(*Trace)
	return t
}

func (t *Trace) append(b *buffer, p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b.size += int64(len(p))
	if !t.bodies {
		return
	}
	n := min(len(p), BodyLimit-len(b.data), t.budget)
	b.data = append(b.data, p[:n]...)
	t.budget -= n
}

type bodyReader struct {
	io.ReadCloser
	trace    *Trace
	buffer   *buffer
	exchange *exchange
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.trace.append(b.buffer, p[:n])
	if err != nil {
		b.trace.mu.Lock()
		b.buffer.readFailed = b.buffer.readFailed || err != io.EOF
		if b.exchange != nil {
			b.exchange.meta.DurationMS = time.Since(b.exchange.started).Milliseconds()
		}
		b.trace.mu.Unlock()
	}
	return n, err
}

func (b *bodyReader) Close() error {
	err := b.ReadCloser.Close()
	if b.exchange != nil {
		b.trace.mu.Lock()
		b.exchange.meta.DurationMS = time.Since(b.exchange.started).Milliseconds()
		b.trace.mu.Unlock()
	}
	return err
}

func (t *Trace) CaptureRequest(body io.ReadCloser) io.ReadCloser {
	if body == nil {
		return nil
	}
	return &bodyReader{ReadCloser: body, trace: t, buffer: &t.request}
}

func (t *Trace) WriteResponse(p []byte, writeErr error) {
	t.append(&t.response, p)
	if writeErr != nil {
		t.mu.Lock()
		t.response.readFailed = true
		t.mu.Unlock()
	}
}

func (t *Trace) Finish(header http.Header) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.responseHeader = header.Clone()
}

// Transport wraps one logical HTTP call. HTTP/2's internal transparent retries
// remain a transport concern, separate from gateway channel retries.
type Transport struct {
	Base      http.RoundTripper
	Trace     *Trace
	ChannelID int
}

func (r Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	t := r.Trace
	t.mu.Lock()
	t.attemptCount++
	if len(t.attempts) >= MaxAttempts {
		t.attemptsTruncated = true
		t.mu.Unlock()
		return r.Base.RoundTrip(req)
	}
	t.addSecrets(req.Header)
	for key, values := range req.URL.Query() {
		if sensitive(key) {
			for _, value := range values {
				t.remember(value)
			}
		}
	}
	e := &exchange{started: time.Now(), requestHeader: req.Header.Clone()}
	e.meta = Attempt{Number: len(t.attempts) + 1, ChannelID: r.ChannelID, Method: req.Method, URL: safeURL(req.URL), StartedAt: e.started.UnixMilli()}
	t.attempts = append(t.attempts, e)
	t.mu.Unlock()
	// Clone rather than mutate the caller's request or a shared client.
	copy := req.Clone(req.Context())
	if req.Body != nil {
		copy.Body = &bodyReader{ReadCloser: req.Body, trace: t, buffer: &e.request}
	}
	resp, err := r.Base.RoundTrip(copy)
	t.mu.Lock()
	e.meta.DurationMS = time.Since(e.started).Milliseconds()
	if err != nil {
		e.meta.Error = "upstream transport failed"
	}
	if resp != nil {
		e.meta.StatusCode = resp.StatusCode
		e.responseHeader = resp.Header.Clone()
	}
	t.mu.Unlock()
	if resp != nil && resp.Body != nil {
		resp.Body = &bodyReader{ReadCloser: resp.Body, trace: t, buffer: &e.response, exchange: e}
	}
	return resp, err
}

func (t *Trace) Data() Data {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := Data{ClientRequest: t.snapshot(t.requestHeader, t.request), ClientResponse: t.snapshot(t.responseHeader, t.response), Attempts: make([]Attempt, 0, len(t.attempts)), AttemptsTruncated: t.attemptsTruncated, AttemptCount: t.attemptCount}
	for _, e := range t.attempts {
		a := e.meta
		a.Request = t.snapshot(e.requestHeader, e.request)
		a.Response = t.snapshot(e.responseHeader, e.response)
		d.Attempts = append(d.Attempts, a)
	}
	return d
}

// Header values use an allowlist: arbitrary provider headers can carry secrets.
func (t *Trace) snapshot(header http.Header, b buffer) Snapshot {
	s := Snapshot{Headers: make(http.Header), Bytes: b.size, State: "complete"}
	for _, key := range []string{"Content-Type", "Content-Encoding", "Accept", "X-Request-Id", "Request-Id"} {
		if value := header.Get(key); value != "" {
			s.Headers.Set(key, t.redact(value))
		}
	}
	if !t.bodies {
		s.State = "disabled"
		return s
	}
	if b.readFailed {
		s.State = "incomplete"
		return s
	}
	if b.size == 0 {
		return s
	}
	if int64(len(b.data)) != b.size {
		s.State = "truncated"
		return s
	}
	if header.Get("Content-Encoding") != "" && header.Get("Content-Encoding") != "identity" {
		s.State = "unsupported"
		return s
	}
	contentType, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	if contentType == "text/event-stream" {
		var lines strings.Builder
		for part := range strings.SplitAfterSeq(string(b.data), "\n") {
			line := strings.TrimSuffix(part, "\n")
			if payload, ok := strings.CutPrefix(line, "data:"); ok && strings.TrimSpace(payload) != "[DONE]" {
				if strings.TrimSpace(payload) == "" {
					lines.WriteString(t.redact(part))
					continue
				}
				clean, valid := t.jsonBody([]byte(payload))
				if !valid {
					s.State = "unsupported"
					return s
				}
				lines.WriteString("data:" + clean)
			} else {
				lines.WriteString(t.redact(line))
			}
			if strings.HasSuffix(part, "\n") {
				lines.WriteByte('\n')
			}
		}
		s.Body = lines.String()
		return s
	}
	if contentType != "application/json" && !strings.HasSuffix(contentType, "+json") {
		s.State = "unsupported"
		return s
	}
	body, ok := t.jsonBody(b.data)
	if !ok {
		s.State = "unsupported"
		return s
	}
	s.Body = body
	return s
}

func sensitive(key string) bool {
	key = strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(key))
	return strings.Contains(key, "authorization") || strings.Contains(key, "cookie") || strings.Contains(key, "secret") || strings.Contains(key, "password") || strings.Contains(key, "apikey") || key == "key" || key == "token" || key == "accesstoken" || key == "refreshtoken" || key == "credential" || key == "signature"
}

func (t *Trace) remember(value string) {
	if value != "" && len(t.secrets) < 128 {
		t.secrets = append(t.secrets, value)
	}
}

func (t *Trace) addSecrets(header http.Header) {
	for key, values := range header {
		if !sensitive(key) {
			continue
		}
		for _, value := range values {
			t.remember(value)
			if scheme, token, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
				t.remember(token)
			}
		}
	}
}

func (t *Trace) redact(value string) string {
	for _, secret := range t.secrets {
		value = strings.ReplaceAll(value, secret, "[REDACTED]")
	}
	return value
}

func (t *Trace) jsonBody(data []byte) (string, bool) {
	var value json.RawMessage
	if common.Unmarshal(data, &value) != nil {
		return "", false
	}
	clean, changed := t.redactJSON(value)
	if !changed {
		return string(data), true
	}
	return string(clean), true
}

// RawMessage preserves number precision, explicit zeros and original bytes
// when no redaction is necessary. JSON decoding never goes through float64.
func (t *Trace) redactJSON(value json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return value, false
	}
	changed := false
	switch trimmed[0] {
	case '{':
		var v map[string]json.RawMessage
		if common.Unmarshal(value, &v) != nil {
			return value, false
		}
		for key, item := range v {
			if sensitive(key) {
				v[key] = json.RawMessage(`"[REDACTED]"`)
				changed = true
			} else {
				clean, modified := t.redactJSON(item)
				v[key] = clean
				changed = changed || modified
			}
		}
		if changed {
			clean, _ := common.Marshal(v)
			return clean, true
		}
	case '[':
		var v []json.RawMessage
		if common.Unmarshal(value, &v) != nil {
			return value, false
		}
		for i := range v {
			clean, modified := t.redactJSON(v[i])
			v[i] = clean
			changed = changed || modified
		}
		if changed {
			clean, _ := common.Marshal(v)
			return clean, true
		}
	case '"':
		var v string
		if common.Unmarshal(value, &v) != nil {
			return value, false
		}
		redacted := t.redact(v)
		if redacted != v {
			clean, _ := common.Marshal(redacted)
			return clean, true
		}
	}
	return value, false
}

func safeURL(u *url.URL) string {
	// Queries and userinfo are deliberately omitted, even for custom credentials.
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

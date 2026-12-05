// Package mockupstream implements a local OpenAI-compatible fault injection server.
package mockupstream

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Server advances a scenario once per upstream call, including gateway retries.
// Use a fresh scenario ID for each client request; exhausted sequences repeat
// their final step. State is held in memory and cleared by restarting the server.
type Server struct {
	TimeoutDelay time.Duration
	Logger       *log.Logger
	mu           sync.Mutex
	scenarios    map[string]*scenario
}

type scenario struct {
	sequence string
	calls    int
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var request struct {
		Model    string `json:"model"`
		User     string `json:"user"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil || common.Unmarshal(body, &request) != nil {
		http.Error(w, "invalid JSON body (maximum 1 MiB)", http.StatusBadRequest)
		return
	}
	step := "200"
	id, attempt := "default", 1
	// Playground users send the directive as a message rather than an API
	// user field. Only the latest user message may select a scenario.
	if request.User == "" {
		for i := len(request.Messages) - 1; i >= 0; i-- {
			if request.Messages[i].Role != "user" {
				continue
			}
			if content, ok := request.Messages[i].Content.(string); ok && strings.HasPrefix(content, "mock:") {
				request.User = content
			}
			break
		}
	}
	if request.User != "" {
		value, ok := strings.CutPrefix(request.User, "mock:")
		var sequence string
		var found bool
		id, sequence, found = strings.Cut(value, ":")
		steps := strings.Split(sequence, ",")
		if !ok || !found || id == "" || len(id) > 128 || len(steps) > 32 {
			http.Error(w, "user must be mock:<unique-request-id>:<steps>", http.StatusBadRequest)
			return
		}
		for _, action := range steps {
			status, _ := strconv.Atoi(action)
			if action != "200" && (status < 400 || status > 599) && action != "disconnect" && action != "stream-disconnect" && action != "timeout" {
				http.Error(w, "steps must be 200, 400-599, disconnect, stream-disconnect or timeout", http.StatusBadRequest)
				return
			}
			if action == "stream-disconnect" && !request.Stream {
				http.Error(w, "stream-disconnect requires stream:true", http.StatusBadRequest)
				return
			}
		}
		s.mu.Lock()
		if s.scenarios == nil {
			s.scenarios = make(map[string]*scenario)
		}
		state := s.scenarios[id]
		if state == nil {
			if len(s.scenarios) >= 10000 {
				s.mu.Unlock()
				http.Error(w, "scenario limit reached; restart mock upstream", http.StatusServiceUnavailable)
				return
			}
			state = &scenario{sequence: sequence}
			s.scenarios[id] = state
		}
		if state.sequence != sequence {
			s.mu.Unlock()
			http.Error(w, "scenario ID already uses a different sequence", http.StatusConflict)
			return
		}
		step = steps[min(state.calls, len(steps)-1)]
		state.calls++
		attempt = state.calls
		s.mu.Unlock()
	}
	if s.Logger != nil {
		s.Logger.Printf("scenario=%q call=%d action=%s", id, attempt, step)
	}
	if step == "timeout" {
		delay := s.TimeoutDelay
		if delay <= 0 {
			delay = 30 * time.Second
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			step = "200"
		}
	}
	if step == "disconnect" {
		// Abort before sending response headers: net/http closes the connection.
		panic(http.ErrAbortHandler)
	}
	if step != "200" && step != "stream-disconnect" {
		status, _ := strconv.Atoi(step)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"mock upstream HTTP %d","type":"server_error","code":"mock_%d"}}`, status, status)
		return
	}
	model, _ := common.Marshal(request.Model)
	if request.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"chatcmpl-mock\",\"object\":\"chat.completion.chunk\",\"model\":%s,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"mock response\"},\"finish_reason\":null}]}\n\n", model)
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		if step == "stream-disconnect" {
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-mock\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-mock","object":"chat.completion","created":1730000000,"model":%s,"choices":[{"index":0,"message":{"role":"assistant","content":"mock response"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, model)
}

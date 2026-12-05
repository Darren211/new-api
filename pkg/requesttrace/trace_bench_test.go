package requesttrace

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func BenchmarkTraceSnapshot(b *testing.B) {
	for _, size := range []int{1024, BodyLimit} {
		body := `{"model":"gpt-4o-mini","api_key":"benchmark-secret","prompt":"` + strings.Repeat("x", size-80) + `"}`
		for _, captureBodies := range []bool{false, true} {
			name := "bodies-disabled"
			if captureBodies {
				name = "bodies-enabled"
			}
			b.Run(name+"/"+strconv.Itoa(size), func(b *testing.B) {
				b.SetBytes(int64(len(body) * 2))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					trace := New(http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer benchmark-secret"}}, captureBodies)
					_, _ = io.Copy(io.Discard, trace.CaptureRequest(io.NopCloser(strings.NewReader(body))))
					trace.WriteResponse([]byte(body), nil)
					trace.Finish(http.Header{"Content-Type": {"application/json"}})
					_, err := common.Marshal(trace.Data())
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

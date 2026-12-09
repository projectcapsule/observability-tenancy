package middleware

import (
	"testing"

	"github.com/go-logr/logr"
	fh "github.com/valyala/fasthttp"
)

func BenchmarkDisabledLogger(b *testing.B) {
	var ctx fh.RequestCtx
	ctx.Request.Header.SetMethod(fh.MethodPost)
	ctx.Request.SetRequestURI("http://proxy/push")
	ctx.Request.Header.Set("X-Scope-OrgID", "tenant")
	ctx.Request.Header.Set("Content-Encoding", "snappy")
	handler := LoggerMiddleware(logr.Discard())(func(ctx *fh.RequestCtx) { ctx.SetStatusCode(fh.StatusOK) })
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handler(&ctx)
	}
}

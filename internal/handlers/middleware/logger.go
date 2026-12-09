package middleware

import (
	"time"

	"github.com/go-logr/logr"
	"github.com/valyala/fasthttp"
)

// LoggerMiddleware logs incoming requests.
func LoggerMiddleware(log logr.Logger) func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
	return func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			debug := log.V(5)
			if !debug.Enabled() {
				next(ctx)

				return
			}

			start := time.Now()
			method := string(ctx.Method())
			url := string(ctx.RequestURI())
			remote := ctx.RemoteAddr().String()

			// Log Headers
			for k, kv := range ctx.Request.Header.AllInOrder() {
				debug.Info("request header", "key", string(k), "value", string(kv))
			}

			// Call the next handler in the chain
			next(ctx)

			// Log after request is handled
			debug.Info("request",
				"method", method,
				"url", url,
				"remote", remote,
				"duration", time.Since(start).String(),
				"status", ctx.Response.StatusCode(),
			)
		}
	}
}

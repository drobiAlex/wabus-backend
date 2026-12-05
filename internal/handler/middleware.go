package handler

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/CAFxX/httpcompression"
	"github.com/klauspost/compress/gzhttp"
)

// CompressionMiddleware negotiates the response encoding from the
// client's Accept-Encoding header, preferring brotli over gzip because
// brotli compresses JSON ~15-20% better at comparable CPU on ARM. If
// the handler has already written Content-Encoding (e.g. the /v1/sync
// pre-gzipped fast path), the middleware leaves the response alone.
// WebSocket upgrades bypass compression entirely: the wrapped
// ResponseWriter stalls the 101 handshake when the client sends
// Accept-Encoding.
func CompressionMiddleware(next http.Handler) http.Handler {
	adapter, err := httpcompression.DefaultAdapter(
		httpcompression.MinSize(1024),
		httpcompression.Prefer(httpcompression.PreferServer),
	)
	if err != nil {
		slog.Error("failed to build compression adapter, falling back to gzip only", "error", err)
		fallback, _ := gzhttp.NewWrapper(
			gzhttp.MinSize(1024),
			gzhttp.CompressionLevel(6),
		)
		return skipWebSocket(next, fallback(next))
	}
	return skipWebSocket(next, adapter(next))
}

// skipWebSocket routes WebSocket upgrade requests to plain with the
// original ResponseWriter (so Hijack works) and everything else to
// compressed.
func skipWebSocket(plain, compressed http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isWebSocketUpgrade(r) {
			plain.ServeHTTP(w, r)
			return
		}
		compressed.ServeHTTP(w, r)
	})
}

func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// GzipMiddleware is kept for callers that explicitly want gzip-only.
func GzipMiddleware(next http.Handler) http.Handler {
	wrapper, _ := gzhttp.NewWrapper(
		gzhttp.MinSize(1024),
		gzhttp.CompressionLevel(6),
	)
	return wrapper(next)
}

func CORSMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, If-None-Match")
		w.Header().Set("Access-Control-Expose-Headers", "ETag")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

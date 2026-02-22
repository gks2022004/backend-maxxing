package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const rateLimitScript = `
local current = redis.call('INCR', KEYS[1])
if current == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if current > tonumber(ARGV[1]) then
  return 0
end
return 1
`

type RedisRateLimiter struct {
	client   *redis.Client
	logger   *slog.Logger
	limit    int
	window   time.Duration
	script   *redis.Script
	onDenied func()
}

func NewRedisRateLimiter(client *redis.Client, logger *slog.Logger, limit int, window time.Duration, onDenied func()) *RedisRateLimiter {
	if onDenied == nil {
		onDenied = func() {}
	}

	return &RedisRateLimiter{
		client:   client,
		logger:   logger,
		limit:    limit,
		window:   window,
		script:   redis.NewScript(rateLimitScript),
		onDenied: onDenied,
	}
}

func (rl *RedisRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subject := "ip:" + clientIP(r)
		if userID, ok := UserIDFromContext(r.Context()); ok && userID != "" {
			subject = "user:" + userID
		}

		allowed, err := rl.allow(r.Context(), subject)
		if err != nil {
			rl.logger.Error("rate limiter failed; allowing request", "error", err, "subject", subject)
			next.ServeHTTP(w, r)
			return
		}
		if !allowed {
			rl.onDenied()
			w.Header().Set("Retry-After", fmt.Sprintf("%.0f", rl.window.Seconds()))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limit exceeded"}` + "\n"))
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (rl *RedisRateLimiter) allow(ctx context.Context, subject string) (bool, error) {
	key := "rl:" + subject
	result, err := rl.script.Run(ctx, rl.client, []string{key}, rl.limit, rl.window.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func clientIP(r *http.Request) string {
	if forwardedFor := r.Header.Get("X-Forwarded-For"); forwardedFor != "" {
		parts := strings.Split(forwardedFor, ",")
		return strings.TrimSpace(parts[0])
	}
	if realIP := r.Header.Get("X-Real-IP"); realIP != "" {
		return realIP
	}
	return r.RemoteAddr
}

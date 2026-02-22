package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/gaurav/backend-maxxing/internal/config"
	"github.com/gaurav/backend-maxxing/internal/metrics"
	appmiddleware "github.com/gaurav/backend-maxxing/internal/middleware"
	"github.com/gaurav/backend-maxxing/internal/store"
)

type Server struct {
	cfg     config.Config
	logger  *slog.Logger
	store   *store.OrderStore
	redis   *redis.Client
	metrics *metrics.Metrics
}

type issueTokenRequest struct {
	UserID string `json:"user_id"`
}

type issueTokenResponse struct {
	Token string `json:"token"`
}

type createOrderRequest struct {
	Symbol     string `json:"symbol"`
	Side       string `json:"side"`
	Quantity   int64  `json:"quantity"`
	PriceCents int64  `json:"price_cents"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func NewServer(cfg config.Config, logger *slog.Logger, store *store.OrderStore, redis *redis.Client, metrics *metrics.Metrics) *Server {
	return &Server{
		cfg:     cfg,
		logger:  logger,
		store:   store,
		redis:   redis,
		metrics: metrics,
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Recoverer)
	r.Use(chimiddleware.NoCache)
	r.Use(s.metrics.HTTPMiddleware)
	r.Use(s.requestLogger)

	r.Get("/healthz", s.handleHealth)
	r.Get("/readyz", s.handleReady)
	r.Handle("/metrics", promhttp.Handler())

	r.Route("/v1", func(r chi.Router) {
		r.Post("/auth/token", s.handleIssueToken)

		r.Group(func(r chi.Router) {
			r.Use(appmiddleware.Auth([]byte(s.cfg.Auth.JWTSecret), s.metrics.AuthFailure))
			rateLimiter := appmiddleware.NewRedisRateLimiter(
				s.redis,
				s.logger,
				s.cfg.RateLimit.Requests,
				s.cfg.RateLimit.Window,
				s.metrics.RateLimitDenied,
			)
			r.Use(rateLimiter.Middleware)

			r.Post("/orders", s.handleCreateOrder)
			r.Get("/orders/{orderID}", s.handleGetOrder)
		})
	})

	return r
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UTC(),
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := s.store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "postgres not ready")
		return
	}
	if err := s.redis.Ping(ctx).Err(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "redis not ready")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleIssueToken(w http.ResponseWriter, r *http.Request) {
	var req issueTokenRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request: %v", err))
		return
	}

	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	if len(userID) > 128 {
		writeError(w, http.StatusBadRequest, "user_id must be <= 128 characters")
		return
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"sub": userID,
		"iat": now.Unix(),
		"exp": now.Add(s.cfg.Auth.TokenTTL).Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenStr, err := token.SignedString([]byte(s.cfg.Auth.JWTSecret))
	if err != nil {
		s.logger.Error("failed to sign token", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	writeJSON(w, http.StatusOK, issueTokenResponse{Token: tokenStr})
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := appmiddleware.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		writeError(w, http.StatusBadRequest, "Idempotency-Key header is required")
		return
	}
	if len(idempotencyKey) > 128 {
		writeError(w, http.StatusBadRequest, "Idempotency-Key must be <= 128 characters")
		return
	}

	var req createOrderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request: %v", err))
		return
	}

	normalizedReq, err := normalizeOrderRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	requestHash, err := hashOrderRequest(normalizedReq)
	if err != nil {
		s.logger.Error("failed to hash order request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	order, replayed, err := s.store.CreateOrder(r.Context(), store.CreateOrderInput{
		UserID:         userID,
		IdempotencyKey: idempotencyKey,
		RequestHash:    requestHash,
		Symbol:         normalizedReq.Symbol,
		Side:           normalizedReq.Side,
		Quantity:       normalizedReq.Quantity,
		PriceCents:     normalizedReq.PriceCents,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrIdempotencyConflict):
			writeError(w, http.StatusConflict, "idempotency key already used with different payload")
		case errors.Is(err, store.ErrMalformedOrderLookup):
			writeError(w, http.StatusConflict, "idempotency key exists but order is unavailable")
		default:
			s.logger.Error("failed to create order", "error", err, "user_id", userID)
			writeError(w, http.StatusInternalServerError, "failed to create order")
		}
		return
	}

	if replayed {
		s.metrics.IdempotencyReplay()
		w.Header().Set("Idempotency-Replayed", "true")
	} else {
		s.metrics.OrderCreated()
	}

	s.cacheOrder(r.Context(), order)

	statusCode := http.StatusCreated
	if replayed {
		statusCode = http.StatusOK
	}
	writeJSON(w, statusCode, order)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := appmiddleware.UserIDFromContext(r.Context())
	if !ok || userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	orderID, err := uuid.Parse(strings.TrimSpace(chi.URLParam(r, "orderID")))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid order id")
		return
	}

	cachedOrder, hit := s.getCachedOrder(r.Context(), userID, orderID)
	if hit {
		writeJSON(w, http.StatusOK, cachedOrder)
		return
	}

	order, err := s.store.GetOrderByID(r.Context(), userID, orderID)
	if err != nil {
		if errors.Is(err, store.ErrOrderNotFound) {
			writeError(w, http.StatusNotFound, "order not found")
			return
		}
		s.logger.Error("failed to get order", "error", err, "user_id", userID, "order_id", orderID)
		writeError(w, http.StatusInternalServerError, "failed to get order")
		return
	}

	s.cacheOrder(r.Context(), order)
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"remote", r.RemoteAddr,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) getCachedOrder(ctx context.Context, userID string, orderID uuid.UUID) (store.Order, bool) {
	key := orderCacheKey(userID, orderID)
	cached, err := s.redis.Get(ctx, key).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			s.logger.Error("redis get failed", "error", err, "key", key)
		}
		s.metrics.CacheMiss()
		return store.Order{}, false
	}

	var order store.Order
	if err := json.Unmarshal([]byte(cached), &order); err != nil {
		s.logger.Error("failed to unmarshal cached order", "error", err, "key", key)
		s.metrics.CacheMiss()
		return store.Order{}, false
	}

	s.metrics.CacheHit()
	return order, true
}

func (s *Server) cacheOrder(ctx context.Context, order store.Order) {
	key := orderCacheKey(order.UserID, order.ID)
	payload, err := json.Marshal(order)
	if err != nil {
		s.logger.Error("failed to marshal order for cache", "error", err, "order_id", order.ID)
		return
	}

	if err := s.redis.Set(ctx, key, payload, s.cfg.Cache.OrderTTL).Err(); err != nil {
		s.logger.Error("failed to set order cache", "error", err, "key", key)
	}
}

func orderCacheKey(userID string, orderID uuid.UUID) string {
	return "order:" + userID + ":" + orderID.String()
}

func normalizeOrderRequest(req createOrderRequest) (createOrderRequest, error) {
	normalized := createOrderRequest{
		Symbol:     strings.ToUpper(strings.TrimSpace(req.Symbol)),
		Side:       strings.ToUpper(strings.TrimSpace(req.Side)),
		Quantity:   req.Quantity,
		PriceCents: req.PriceCents,
	}

	if normalized.Symbol == "" {
		return createOrderRequest{}, errors.New("symbol is required")
	}
	if len(normalized.Symbol) > 32 {
		return createOrderRequest{}, errors.New("symbol must be <= 32 characters")
	}
	if normalized.Side != "BUY" && normalized.Side != "SELL" {
		return createOrderRequest{}, errors.New("side must be BUY or SELL")
	}
	if normalized.Quantity <= 0 {
		return createOrderRequest{}, errors.New("quantity must be > 0")
	}
	if normalized.PriceCents <= 0 {
		return createOrderRequest{}, errors.New("price_cents must be > 0")
	}

	return normalized, nil
}

func hashOrderRequest(req createOrderRequest) (string, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(payload)
	return hex.EncodeToString(hash[:]), nil
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		return err
	}

	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}

	return nil
}

func writeJSON(w http.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, statusCode int, message string) {
	writeJSON(w, statusCode, errorResponse{Error: message})
}

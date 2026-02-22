package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrOrderNotFound        = errors.New("order not found")
	ErrIdempotencyConflict  = errors.New("idempotency key reused with different payload")
	ErrMalformedOrderLookup = errors.New("idempotency entry does not reference an order")
)

type Order struct {
	ID         uuid.UUID `json:"id"`
	UserID     string    `json:"user_id"`
	Symbol     string    `json:"symbol"`
	Side       string    `json:"side"`
	Quantity   int64     `json:"quantity"`
	PriceCents int64     `json:"price_cents"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type CreateOrderInput struct {
	UserID         string
	IdempotencyKey string
	RequestHash    string
	Symbol         string
	Side           string
	Quantity       int64
	PriceCents     int64
}

type OrderStore struct {
	db *pgxpool.Pool
}

func NewOrderStore(db *pgxpool.Pool) *OrderStore {
	return &OrderStore{db: db}
}

func (s *OrderStore) Ping(ctx context.Context) error {
	return s.db.Ping(ctx)
}

func (s *OrderStore) CreateOrder(ctx context.Context, in CreateOrderInput) (Order, bool, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Order{}, false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) // nolint:errcheck

	// Serialize requests for the same (user, idempotency key) tuple.
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2, 0))`, in.UserID, in.IdempotencyKey)
	if err != nil {
		return Order{}, false, fmt.Errorf("acquire idempotency lock: %w", err)
	}

	existingOrder, replayed, err := s.findExistingByIdempotency(ctx, tx, in.UserID, in.IdempotencyKey, in.RequestHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Continue to create a new order.
		} else {
			return Order{}, false, err
		}
	} else {
		if err := tx.Commit(ctx); err != nil {
			return Order{}, false, fmt.Errorf("commit replay tx: %w", err)
		}
		return existingOrder, replayed, nil
	}

	order, err := s.insertOrder(ctx, tx, in)
	if err != nil {
		return Order{}, false, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO idempotency_keys (user_id, idempotency_key, request_hash, order_id)
		VALUES ($1, $2, $3, $4)
	`, in.UserID, in.IdempotencyKey, in.RequestHash, order.ID)
	if err != nil {
		return Order{}, false, fmt.Errorf("insert idempotency key: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Order{}, false, fmt.Errorf("commit create tx: %w", err)
	}

	return order, false, nil
}

func (s *OrderStore) findExistingByIdempotency(
	ctx context.Context,
	tx pgx.Tx,
	userID string,
	idempotencyKey string,
	requestHash string,
) (Order, bool, error) {
	var existingHash string
	var existingOrderID uuid.UUID

	err := tx.QueryRow(ctx, `
		SELECT request_hash, order_id
		FROM idempotency_keys
		WHERE user_id = $1 AND idempotency_key = $2
	`, userID, idempotencyKey).Scan(&existingHash, &existingOrderID)
	if err != nil {
		return Order{}, false, err
	}

	if existingHash != requestHash {
		return Order{}, false, ErrIdempotencyConflict
	}

	order, err := s.getOrderByIDTx(ctx, tx, userID, existingOrderID)
	if err != nil {
		if errors.Is(err, ErrOrderNotFound) {
			return Order{}, false, ErrMalformedOrderLookup
		}
		return Order{}, false, err
	}

	return order, true, nil
}

func (s *OrderStore) insertOrder(ctx context.Context, tx pgx.Tx, in CreateOrderInput) (Order, error) {
	var order Order

	err := tx.QueryRow(ctx, `
		INSERT INTO orders (user_id, symbol, side, quantity, price_cents, status)
		VALUES ($1, $2, $3, $4, $5, 'NEW')
		RETURNING id, user_id, symbol, side, quantity, price_cents, status, created_at, updated_at
	`, in.UserID, in.Symbol, in.Side, in.Quantity, in.PriceCents).Scan(
		&order.ID,
		&order.UserID,
		&order.Symbol,
		&order.Side,
		&order.Quantity,
		&order.PriceCents,
		&order.Status,
		&order.CreatedAt,
		&order.UpdatedAt,
	)
	if err != nil {
		return Order{}, fmt.Errorf("insert order: %w", err)
	}

	return order, nil
}

func (s *OrderStore) GetOrderByID(ctx context.Context, userID string, orderID uuid.UUID) (Order, error) {
	row := s.db.QueryRow(ctx, `
		SELECT id, user_id, symbol, side, quantity, price_cents, status, created_at, updated_at
		FROM orders
		WHERE user_id = $1 AND id = $2
	`, userID, orderID)

	var order Order
	err := row.Scan(
		&order.ID,
		&order.UserID,
		&order.Symbol,
		&order.Side,
		&order.Quantity,
		&order.PriceCents,
		&order.Status,
		&order.CreatedAt,
		&order.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Order{}, ErrOrderNotFound
		}
		return Order{}, fmt.Errorf("select order: %w", err)
	}

	return order, nil
}

func (s *OrderStore) getOrderByIDTx(ctx context.Context, tx pgx.Tx, userID string, orderID uuid.UUID) (Order, error) {
	var order Order
	err := tx.QueryRow(ctx, `
		SELECT id, user_id, symbol, side, quantity, price_cents, status, created_at, updated_at
		FROM orders
		WHERE user_id = $1 AND id = $2
	`, userID, orderID).Scan(
		&order.ID,
		&order.UserID,
		&order.Symbol,
		&order.Side,
		&order.Quantity,
		&order.PriceCents,
		&order.Status,
		&order.CreatedAt,
		&order.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Order{}, ErrOrderNotFound
		}
		return Order{}, fmt.Errorf("select order in tx: %w", err)
	}

	return order, nil
}

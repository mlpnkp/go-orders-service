package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"example.com/order-service/internal/order"
)

const (
	selectOrderSQL          = `SELECT id, status, total_price, created_at FROM orders WHERE id = $1`
	selectOrderForUpdateSQL = selectOrderSQL + ` FOR UPDATE`
)

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type OrderRepository struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

func NewOrderRepository(pool *pgxpool.Pool, queryTimeout time.Duration) *OrderRepository {
	return &OrderRepository{pool: pool, timeout: queryTimeout}
}

func (r *OrderRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	err := r.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO orders (status, total_price, created_at) VALUES ($1, $2, $3) RETURNING id`,
			value.Status, value.TotalPrice, value.CreatedAt,
		).Scan(&value.ID)
		if err != nil {
			return fmt.Errorf("insert order: %w", err)
		}
		if err := insertItems(ctx, tx, value.ID, value.Items); err != nil {
			return err
		}
		return insertHistory(ctx, tx, value.ID, value.History)
	})
	if err != nil {
		return order.Order{}, fmt.Errorf("create order: %w", err)
	}
	return value, nil
}

func (r *OrderRepository) GetByID(ctx context.Context, id int64) (order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	return loadOrder(ctx, r.pool, selectOrderSQL, id)
}

func (r *OrderRepository) List(ctx context.Context) ([]order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	rows, err := r.pool.Query(ctx, `SELECT id, status, total_price, created_at FROM orders ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("select orders: %w", err)
	}
	orders, err := pgx.CollectRows(rows, scanOrder)
	if err != nil {
		return nil, fmt.Errorf("scan orders: %w", err)
	}

	byID := make(map[int64]*order.Order, len(orders))
	for i := range orders {
		orders[i].Items = []order.Item{}
		byID[orders[i].ID] = &orders[i]
	}
	if err := attachItems(ctx, r.pool, byID); err != nil {
		return nil, err
	}
	return orders, nil
}

func (r *OrderRepository) Update(ctx context.Context, id int64, apply func(current *order.Order) error) (order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	var updated order.Order
	err := r.inTx(ctx, func(tx pgx.Tx) error {
		current, err := loadOrder(ctx, tx, selectOrderForUpdateSQL, id)
		if err != nil {
			return err
		}
		known := len(current.History)
		if err := apply(&current); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE orders SET status = $2 WHERE id = $1`, id, current.Status); err != nil {
			return fmt.Errorf("update order status: %w", err)
		}
		if err := insertHistory(ctx, tx, id, current.History[known:]); err != nil {
			return err
		}
		updated = current
		return nil
	})
	if err != nil {
		return order.Order{}, err
	}
	return updated, nil
}

func (r *OrderRepository) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.timeout)
	defer cancel()

	if err := fn(tx); err != nil {
		if rollbackErr := tx.Rollback(finishCtx); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("rollback: %w", rollbackErr))
		}
		return err
	}
	if err := tx.Commit(finishCtx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

func loadOrder(ctx context.Context, q querier, query string, id int64) (order.Order, error) {
	rows, err := q.Query(ctx, query, id)
	if err != nil {
		return order.Order{}, fmt.Errorf("select order %d: %w", id, err)
	}
	found, err := pgx.CollectExactlyOneRow(rows, scanOrder)
	if errors.Is(err, pgx.ErrNoRows) {
		return order.Order{}, fmt.Errorf("order %d: %w", id, order.ErrOrderNotFound)
	}
	if err != nil {
		return order.Order{}, fmt.Errorf("scan order %d: %w", id, err)
	}

	found.Items = []order.Item{}
	byID := map[int64]*order.Order{id: &found}
	if err := attachItems(ctx, q, byID, id); err != nil {
		return order.Order{}, err
	}
	if err := attachHistory(ctx, q, byID, []int64{id}); err != nil {
		return order.Order{}, err
	}
	return found, nil
}

func scanOrder(row pgx.CollectableRow) (order.Order, error) {
	var o order.Order
	err := row.Scan(&o.ID, &o.Status, &o.TotalPrice, &o.CreatedAt)
	o.CreatedAt = o.CreatedAt.UTC()
	return o, err
}

func attachItems(ctx context.Context, q querier, byID map[int64]*order.Order, only ...int64) error {
	query := `SELECT order_id, name, quantity, price FROM order_items ORDER BY order_id, position`
	var args []any
	if len(only) > 0 {
		query = `SELECT order_id, name, quantity, price FROM order_items WHERE order_id = ANY($1) ORDER BY order_id, position`
		args = append(args, only)
	}
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("select order items: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var orderID int64
		var item order.Item
		if err := rows.Scan(&orderID, &item.Name, &item.Quantity, &item.Price); err != nil {
			return fmt.Errorf("scan order item: %w", err)
		}
		if o, ok := byID[orderID]; ok {
			o.Items = append(o.Items, item)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read order items: %w", err)
	}
	return nil
}

func attachHistory(ctx context.Context, q querier, byID map[int64]*order.Order, only []int64) error {
	rows, err := q.Query(ctx,
		`SELECT order_id, status, changed_at FROM order_status_history WHERE order_id = ANY($1) ORDER BY order_id, id`, only)
	if err != nil {
		return fmt.Errorf("select status history: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var orderID int64
		var change order.StatusChange
		if err := rows.Scan(&orderID, &change.Status, &change.ChangedAt); err != nil {
			return fmt.Errorf("scan status change: %w", err)
		}
		change.ChangedAt = change.ChangedAt.UTC()
		if o, ok := byID[orderID]; ok {
			o.History = append(o.History, change)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read status history: %w", err)
	}
	return nil
}

func insertItems(ctx context.Context, q querier, orderID int64, items []order.Item) error {
	batch := &pgx.Batch{}
	for position, item := range items {
		batch.Queue(`INSERT INTO order_items (order_id, position, name, quantity, price) VALUES ($1, $2, $3, $4, $5)`,
			orderID, position, item.Name, item.Quantity, item.Price)
	}
	if err := q.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("insert order items: %w", err)
	}
	return nil
}

func insertHistory(ctx context.Context, q querier, orderID int64, changes []order.StatusChange) error {
	batch := &pgx.Batch{}
	for _, change := range changes {
		batch.Queue(`INSERT INTO order_status_history (order_id, status, changed_at) VALUES ($1, $2, $3)`,
			orderID, change.Status, change.ChangedAt)
	}
	if err := q.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("insert status history: %w", err)
	}
	return nil
}

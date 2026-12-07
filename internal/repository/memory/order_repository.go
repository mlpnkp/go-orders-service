package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"example.com/order-service/internal/order"
)

type OrderRepository struct {
	mu     sync.RWMutex
	orders map[int64]order.Order
	lastID int64
}

func NewOrderRepository() *OrderRepository {
	return &OrderRepository{orders: make(map[int64]order.Order)}
}

func (r *OrderRepository) Create(_ context.Context, value order.Order) (order.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.lastID++
	value.ID = r.lastID
	r.orders[value.ID] = clone(value)
	return value, nil
}

func (r *OrderRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	stored, ok := r.orders[id]
	if !ok {
		return order.Order{}, fmt.Errorf("order %d: %w", id, order.ErrOrderNotFound)
	}
	return clone(stored), nil
}

func (r *OrderRepository) List(_ context.Context) ([]order.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]order.Order, 0, len(r.orders))
	for _, stored := range r.orders {
		result = append(result, clone(stored))
	}
	slices.SortFunc(result, func(a, b order.Order) int { return cmp.Compare(a.ID, b.ID) })
	return result, nil
}

func (r *OrderRepository) Update(_ context.Context, value order.Order) (order.Order, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.orders[value.ID]; !ok {
		return order.Order{}, fmt.Errorf("order %d: %w", value.ID, order.ErrOrderNotFound)
	}
	r.orders[value.ID] = clone(value)
	return value, nil
}

func clone(o order.Order) order.Order {
	o.Items = slices.Clone(o.Items)
	o.History = slices.Clone(o.History)
	return o
}

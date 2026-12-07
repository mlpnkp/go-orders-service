package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"example.com/order-service/migrations"
)

func openDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := postgres.Connect(ctx, url, 5)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, err = postgres.Migrate(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `TRUNCATE orders, order_items, order_status_history RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	return pool
}

func newRepo(pool *pgxpool.Pool) *postgres.OrderRepository {
	return postgres.NewOrderRepository(pool, 3*time.Second)
}

func newOrder() order.Order {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return order.Order{
		Items:      []order.Item{{Name: "Keyboard", Quantity: 1, Price: 500000}, {Name: "Mouse", Quantity: 3, Price: 150000}},
		TotalPrice: 950000,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	}
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n))
	return n
}

func TestAPIScenario(t *testing.T) {
	pool := openDB(t)
	svc := service.NewOrderService(newRepo(pool), time.Now)
	server := httptest.NewServer(handler.NewRouter(svc, slog.New(slog.NewJSONHandler(io.Discard, nil))))
	t.Cleanup(server.Close)

	steps := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantBody   string
	}{
		{name: "health", method: http.MethodGet, path: "/health", wantStatus: http.StatusOK, wantBody: `"status":"ok"`},
		{name: "create", method: http.MethodPost, path: "/api/v1/orders", body: `{"items":[{"name":"Keyboard","quantity":1,"price":500000},{"name":"Mouse","quantity":3,"price":150000}]}`, wantStatus: http.StatusCreated, wantBody: `"total_price":950000`},
		{name: "invalid order", method: http.MethodPost, path: "/api/v1/orders", body: `{"items":[]}`, wantStatus: http.StatusBadRequest, wantBody: `"code":"VALIDATION_ERROR"`},
		{name: "get", method: http.MethodGet, path: "/api/v1/orders/1", wantStatus: http.StatusOK, wantBody: `"name":"Mouse"`},
		{name: "list", method: http.MethodGet, path: "/api/v1/orders", wantStatus: http.StatusOK, wantBody: `"id":1`},
		{name: "missing order", method: http.MethodGet, path: "/api/v1/orders/42", wantStatus: http.StatusNotFound, wantBody: `"code":"ORDER_NOT_FOUND"`},
		{name: "skip processing", method: http.MethodPatch, path: "/api/v1/orders/1/status", body: `{"status":"completed"}`, wantStatus: http.StatusConflict, wantBody: `"code":"INVALID_STATUS_TRANSITION"`},
		{name: "to processing", method: http.MethodPatch, path: "/api/v1/orders/1/status", body: `{"status":"processing"}`, wantStatus: http.StatusOK, wantBody: `"status":"processing"`},
		{name: "to completed", method: http.MethodPatch, path: "/api/v1/orders/1/status", body: `{"status":"completed"}`, wantStatus: http.StatusOK, wantBody: `"status":"completed"`},
		{name: "final status", method: http.MethodPatch, path: "/api/v1/orders/1/status", body: `{"status":"cancelled"}`, wantStatus: http.StatusConflict, wantBody: `"code":"INVALID_STATUS_TRANSITION"`},
		{name: "history", method: http.MethodGet, path: "/api/v1/orders/1/history", wantStatus: http.StatusOK, wantBody: `"status":"completed"`},
	}

	for _, step := range steps {
		req, err := http.NewRequest(step.method, server.URL+step.path, strings.NewReader(step.body))
		require.NoError(t, err)
		if step.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		assert.Equal(t, step.wantStatus, resp.StatusCode, step.name)
		assert.Contains(t, string(body), step.wantBody, step.name)
	}

	resp, err := server.Client().Get(server.URL + "/api/v1/orders/1/history")
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	var history []order.StatusChange
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&history))
	statuses := make([]order.Status, 0, len(history))
	for _, change := range history {
		statuses = append(statuses, change.Status)
	}
	assert.Equal(t, []order.Status{order.StatusNew, order.StatusProcessing, order.StatusCompleted}, statuses)
	assert.Equal(t, 1, count(t, pool, "orders"))
	assert.Equal(t, 2, count(t, pool, "order_items"))
	assert.Equal(t, 3, count(t, pool, "order_status_history"))
}

func TestRepositoryRoundTrip(t *testing.T) {
	pool := openDB(t)
	repo := newRepo(pool)
	ctx := context.Background()

	created, err := repo.Create(ctx, newOrder())
	require.NoError(t, err)
	second, err := repo.Create(ctx, newOrder())
	require.NoError(t, err)

	got, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created, got)

	all, err := repo.List(ctx)
	require.NoError(t, err)
	created.History, second.History = nil, nil
	assert.Equal(t, []order.Order{created, second}, all)

	_, err = repo.GetByID(ctx, 999)
	require.ErrorIs(t, err, order.ErrOrderNotFound)
	_, err = repo.Update(ctx, 999, func(*order.Order) error { return nil })
	require.ErrorIs(t, err, order.ErrOrderNotFound)
}

func TestCreateIsAtomic(t *testing.T) {
	pool := openDB(t)
	broken := newOrder()
	broken.Items = append(broken.Items, order.Item{Name: "Broken", Quantity: 0, Price: 1})

	_, err := newRepo(pool).Create(context.Background(), broken)

	require.Error(t, err)
	assert.Zero(t, count(t, pool, "orders"))
	assert.Zero(t, count(t, pool, "order_items"))
	assert.Zero(t, count(t, pool, "order_status_history"))
}

func TestUpdateRollsBackWhenRuleFails(t *testing.T) {
	pool := openDB(t)
	repo := newRepo(pool)
	ctx := context.Background()
	created, err := repo.Create(ctx, newOrder())
	require.NoError(t, err)
	errRule := errors.New("rule failed")

	_, err = repo.Update(ctx, created.ID, func(current *order.Order) error {
		current.Status = order.StatusProcessing
		current.History = append(current.History, order.StatusChange{Status: order.StatusProcessing, ChangedAt: time.Now().UTC()})
		return errRule
	})

	require.ErrorIs(t, err, errRule)
	got, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, order.StatusNew, got.Status)
	assert.Equal(t, 1, count(t, pool, "order_status_history"))
}

func TestConcurrentStatusChangesKeepOneWinner(t *testing.T) {
	pool := openDB(t)
	repo := postgres.NewOrderRepository(pool, 10*time.Second)
	ctx := context.Background()
	created, err := repo.Create(ctx, newOrder())
	require.NoError(t, err)
	errAlreadyChanged := errors.New("status already changed")

	toProcessing := func(current *order.Order) error {
		if current.Status != order.StatusNew {
			return errAlreadyChanged
		}
		time.Sleep(200 * time.Millisecond)
		current.Status = order.StatusProcessing
		current.History = append(current.History, order.StatusChange{Status: order.StatusProcessing, ChangedAt: time.Now().UTC()})
		return nil
	}

	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = repo.Update(ctx, created.ID, toProcessing)
		}()
	}
	wg.Wait()

	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, errAlreadyChanged)
	}
	assert.Equal(t, 1, succeeded)
	assert.Equal(t, 2, count(t, pool, "order_status_history"))
}

func TestQueryTimeout(t *testing.T) {
	pool := openDB(t)
	repo := postgres.NewOrderRepository(pool, time.Nanosecond)

	_, err := repo.List(context.Background())

	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestMigrationsUpDownUp(t *testing.T) {
	pool := openDB(t)
	ctx := context.Background()

	applied, err := postgres.Migrate(ctx, pool)
	require.NoError(t, err)
	assert.Empty(t, applied)

	db := stdlib.OpenDB(*pool.Config().ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	require.NoError(t, err)

	_, err = provider.DownTo(ctx, 0)
	require.NoError(t, err)
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('orders') IS NOT NULL`).Scan(&exists))
	assert.False(t, exists)

	_, err = provider.Up(ctx)
	require.NoError(t, err)
	assert.Zero(t, count(t, pool, "orders"))
}

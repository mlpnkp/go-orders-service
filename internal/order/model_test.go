package order_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"example.com/order-service/internal/order"
)

func TestStatusValid(t *testing.T) {
	tests := []struct {
		status order.Status
		want   bool
	}{
		{status: order.StatusNew, want: true},
		{status: order.StatusProcessing, want: true},
		{status: order.StatusCompleted, want: true},
		{status: order.StatusCancelled, want: true},
		{status: "shipped", want: false},
		{status: "", want: false},
		{status: "NEW", want: false},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			assert.Equal(t, tt.want, tt.status.Valid())
		})
	}
}

func TestStatusCanTransitionTo(t *testing.T) {
	tests := []struct {
		from order.Status
		to   order.Status
		want bool
	}{
		{from: order.StatusNew, to: order.StatusNew, want: false},
		{from: order.StatusNew, to: order.StatusProcessing, want: true},
		{from: order.StatusNew, to: order.StatusCompleted, want: false},
		{from: order.StatusNew, to: order.StatusCancelled, want: true},
		{from: order.StatusProcessing, to: order.StatusNew, want: false},
		{from: order.StatusProcessing, to: order.StatusProcessing, want: false},
		{from: order.StatusProcessing, to: order.StatusCompleted, want: true},
		{from: order.StatusProcessing, to: order.StatusCancelled, want: true},
		{from: order.StatusCompleted, to: order.StatusNew, want: false},
		{from: order.StatusCompleted, to: order.StatusProcessing, want: false},
		{from: order.StatusCompleted, to: order.StatusCompleted, want: false},
		{from: order.StatusCompleted, to: order.StatusCancelled, want: false},
		{from: order.StatusCancelled, to: order.StatusNew, want: false},
		{from: order.StatusCancelled, to: order.StatusProcessing, want: false},
		{from: order.StatusCancelled, to: order.StatusCompleted, want: false},
		{from: order.StatusCancelled, to: order.StatusCancelled, want: false},
		{from: "shipped", to: order.StatusProcessing, want: false},
		{from: order.StatusNew, to: "shipped", want: false},
	}

	for _, tt := range tests {
		t.Run(string(tt.from)+" to "+string(tt.to), func(t *testing.T) {
			assert.Equal(t, tt.want, tt.from.CanTransitionTo(tt.to))
		})
	}
}

func TestValidationError(t *testing.T) {
	err := error(&order.ValidationError{Field: "items[0].price", Reason: "must be greater than 0"})

	assert.EqualError(t, err, "items[0].price must be greater than 0")
	require.ErrorIs(t, err, order.ErrInvalidOrder)
	var validationErr *order.ValidationError
	require.ErrorAs(t, err, &validationErr)
	assert.Equal(t, "items[0].price", validationErr.Field)
}

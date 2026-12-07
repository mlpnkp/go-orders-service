package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"example.com/order-service/internal/config"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    config.Config
		wantErr bool
	}{
		{
			name: "defaults",
			env:  map[string]string{"DATABASE_URL": "postgres://db"},
			want: config.Config{HTTPAddr: ":8080", DatabaseURL: "postgres://db", DBMaxConns: 10, DBQueryTimeout: 3 * time.Second, ShutdownTimeout: 10 * time.Second},
		},
		{
			name: "overrides",
			env:  map[string]string{"DATABASE_URL": "postgres://db", "HTTP_ADDR": ":9090", "DB_MAX_CONNS": "4", "DB_QUERY_TIMEOUT": "500ms", "SHUTDOWN_TIMEOUT": "1m"},
			want: config.Config{HTTPAddr: ":9090", DatabaseURL: "postgres://db", DBMaxConns: 4, DBQueryTimeout: 500 * time.Millisecond, ShutdownTimeout: time.Minute},
		},
		{name: "missing database url", env: map[string]string{}, wantErr: true},
		{name: "bad max conns", env: map[string]string{"DATABASE_URL": "postgres://db", "DB_MAX_CONNS": "0"}, wantErr: true},
		{name: "bad query timeout", env: map[string]string{"DATABASE_URL": "postgres://db", "DB_QUERY_TIMEOUT": "soon"}, wantErr: true},
		{name: "negative shutdown timeout", env: map[string]string{"DATABASE_URL": "postgres://db", "SHUTDOWN_TIMEOUT": "-1s"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range []string{"HTTP_ADDR", "DATABASE_URL", "DB_MAX_CONNS", "DB_QUERY_TIMEOUT", "SHUTDOWN_TIMEOUT"} {
				t.Setenv(key, tt.env[key])
			}

			got, err := config.Load()

			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

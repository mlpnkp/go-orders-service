package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

var ErrMissingDatabaseURL = errors.New("DATABASE_URL is not set")

type Config struct {
	HTTPAddr        string
	DatabaseURL     string
	DBMaxConns      int32
	DBQueryTimeout  time.Duration
	ShutdownTimeout time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:    cmp.Or(os.Getenv("HTTP_ADDR"), ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, ErrMissingDatabaseURL
	}

	maxConns, err := strconv.ParseInt(cmp.Or(os.Getenv("DB_MAX_CONNS"), "10"), 10, 32)
	if err != nil || maxConns < 1 {
		return Config{}, fmt.Errorf("DB_MAX_CONNS %q: must be a positive integer", os.Getenv("DB_MAX_CONNS"))
	}
	cfg.DBMaxConns = int32(maxConns)

	if cfg.DBQueryTimeout, err = duration("DB_QUERY_TIMEOUT", "3s"); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = duration("SHUTDOWN_TIMEOUT", "10s"); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func duration(key, fallback string) (time.Duration, error) {
	raw := cmp.Or(os.Getenv(key), fallback)
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s %q: must be a positive duration like 3s", key, raw)
	}
	return value, nil
}

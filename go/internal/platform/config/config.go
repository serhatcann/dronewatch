// Package config reads settings from environment variables. docker-compose.yml holds the
// defaults, and .env.example documents them.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
)

// String returns the variable, or def when it is unset or empty.
func String(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Int returns the variable as an integer, or def when it is unset or empty.
func Int(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not an integer", key, v)
	}
	return n, nil
}

// Logger returns a JSON logger at LOG_LEVEL (debug, info, warn or error; default info).
func Logger() *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(String("LOG_LEVEL", "info"))) // invalid → info
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
}

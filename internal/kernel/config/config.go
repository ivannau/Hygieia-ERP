// Package config loads process configuration from the environment. Missing
// required keys fail at startup, never at first use.
package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Config is an immutable view over the process environment.
type Config struct {
	values map[string]string
}

// Load parses KEY=VALUE pairs as returned by os.Environ.
func Load(environ []string) *Config {
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		values[key] = value
	}
	return &Config{values: values}
}

// String returns the value or fallback when the key is empty.
func (c *Config) String(key, fallback string) string {
	if value := strings.TrimSpace(c.values[key]); value != "" {
		return value
	}
	return fallback
}

// Lookup returns the raw value for key and whether the environment named it.
// Unlike String it distinguishes an unset key from a key set to an empty value.
func (c *Config) Lookup(key string) (string, bool) {
	value, ok := c.values[key]
	return value, ok
}

// Required returns the value or an error when the key is missing.
func (c *Config) Required(key string) (string, error) {
	value := strings.TrimSpace(c.values[key])
	if value == "" {
		return "", fmt.Errorf("config: %s is required", key)
	}
	return value, nil
}

// Int parses an integer value, falling back when the key is empty.
func (c *Config) Int(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(c.values[key])
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s is not an integer: %w", key, err)
	}
	return value, nil
}

// Bool parses a boolean value, falling back when the key is empty.
func (c *Config) Bool(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(c.values[key])
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("config: %s is not a boolean: %w", key, err)
	}
	return value, nil
}

// Duration parses a duration value, falling back when the key is empty.
func (c *Config) Duration(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(c.values[key])
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s is not a duration: %w", key, err)
	}
	return value, nil
}

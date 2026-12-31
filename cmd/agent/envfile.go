package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// withEnvFile returns a getenv that falls back to the KEY=VALUE lines in path.
// Real environment variables win, and a missing file is not an error. Names in
// the file are upper-cased, so Gemini_API_KEY works as GEMINI_API_KEY.
func withEnvFile(path string, getenv func(string) string) (func(string) string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return getenv, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}

	values := make(map[string]string)
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			// Never quote the line itself: it may be a secret.
			return nil, fmt.Errorf("%s line %d: want NAME=value", path, i+1)
		}
		values[strings.ToUpper(strings.TrimSpace(name))] = unquote(strings.TrimSpace(value))
	}

	return func(key string) string {
		if value := getenv(key); value != "" {
			return value
		}
		return values[key]
	}, nil
}

// unquote removes one matching pair of surrounding quotes.
func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}

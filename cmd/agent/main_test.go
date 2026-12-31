package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestNewProvider(t *testing.T) {
	openRouter := map[string]string{"OPENROUTER_API_KEY": "k", "OPENROUTER_MODEL": "m"}
	tests := []struct {
		name     string
		env      map[string]string
		wantType string
		wantName string // for vendors that share the OpenRouterProvider type
		wantErr  string
	}{
		{name: "defaults to openrouter", env: openRouter, wantType: "*provider.OpenRouterProvider"},
		{name: "selects gemini", env: map[string]string{"POSEIDON_PROVIDER": "gemini", "GEMINI_API_KEY": "k", "GEMINI_MODEL": "m"}, wantType: "*provider.GeminiProvider"},
		{name: "gemini uses a default model", env: map[string]string{"POSEIDON_PROVIDER": "gemini", "GEMINI_API_KEY": "k"}, wantType: "*provider.GeminiProvider"},
		{name: "gemini without a key", env: map[string]string{"POSEIDON_PROVIDER": "gemini"}, wantErr: "GEMINI_API_KEY"},
		{name: "only a gemini key selects gemini", env: map[string]string{"GEMINI_API_KEY": "k"}, wantType: "*provider.GeminiProvider"},
		{name: "openrouter wins when both keys are set", env: map[string]string{"GEMINI_API_KEY": "k", "OPENROUTER_API_KEY": "k", "OPENROUTER_MODEL": "m"}, wantType: "*provider.OpenRouterProvider"},
		{name: "openrouter without settings", env: nil, wantErr: "OPENROUTER_API_KEY"},
		{name: "selects nvidia", env: map[string]string{"POSEIDON_PROVIDER": "nvidia", "NVIDIA_API_KEY": "k"}, wantName: "nvidia"},
		{name: "API_KEY_1 is accepted as the nvidia key", env: map[string]string{"API_KEY_1": "k"}, wantName: "nvidia"},
		{name: "nvidia wins over gemini", env: map[string]string{"API_KEY_1": "k", "GEMINI_API_KEY": "k"}, wantName: "nvidia"},
		{name: "openrouter wins over nvidia", env: map[string]string{"API_KEY_1": "k", "OPENROUTER_API_KEY": "k", "OPENROUTER_MODEL": "m"}, wantName: "openrouter"},
		{name: "nvidia without a key", env: map[string]string{"POSEIDON_PROVIDER": "nvidia"}, wantErr: "NVIDIA_API_KEY"},
		{name: "unknown provider", env: map[string]string{"POSEIDON_PROVIDER": "nope"}, wantErr: "nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newProvider(func(key string) string { return tt.env[key] })

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantName != "" {
				named, ok := got.(interface{ Name() string })
				if !ok || named.Name() != tt.wantName {
					t.Fatalf("provider = %T, want one named %q", got, tt.wantName)
				}
				return
			}
			if gotType := fmt.Sprintf("%T", got); gotType != tt.wantType {
				t.Errorf("provider = %s, want %s", gotType, tt.wantType)
			}
		})
	}
}

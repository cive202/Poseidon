package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/cive202/Poseidon/internal/core"
	"github.com/cive202/Poseidon/internal/provider"
	"github.com/cive202/Poseidon/internal/tools"
)

const (
	envFile            = ".env"
	defaultGeminiModel = "gemini-3.8-flash"
	defaultNvidiaModel = "nvidia/nemotron-3-ultra-550b-a55b"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: poseidon <task>")
		os.Exit(2)
	}

	task := strings.Join(os.Args[1:], " ")

	getenv, err := withEnvFile(envFile, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	llm, err := newProvider(getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)

	defer stop()

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: get cwd: %v", err)
		os.Exit(1)
	}

	system := "You are a coding agent with access to tools. When the user mentions a file, you MUST call the read_file tool first. Example: if the user says \"read go.mod\", call read_file with {\"file_path\": \"go.mod\"}. Then answer based only on the tool result."

	registry := tools.NewRegistry(tools.Env{CWD: cwd}, tools.NewReadFileTool())
	agent := core.NewAgent(
		llm,
		registry,
		system,
		core.Budget{MaxTurns: 10},
	)

	exitCode := 0

	for event := range agent.Run(ctx, task) {
		switch event.Type {
		case core.EventError:
			fmt.Fprintf(os.Stderr, "error: %v\n", event.Err)
			exitCode = 1
		case core.EventRunEnd:
			fmt.Fprint(os.Stdout, event.FinalText)
			fmt.Fprintf(os.Stderr, "\nrun ended: %s\n", event.Reason)
		case core.EventTurnEnd:
			fmt.Fprintf(os.Stderr, "· turn · in=%d out=%d · %s\n", event.Usage.InputTokens, event.Usage.OutputTokens, event.StopReason)
		case core.EventToolCall:
			fmt.Fprintf(os.Stderr, "→ %s %s\n", event.ToolName, event.Input)
		case core.EventToolResult:
			fmt.Fprintf(os.Stderr, "← %s (isError=%v)\n", event.Content, event.IsError)
		case core.EventTextDelta:
			fmt.Fprint(os.Stdout, event.Text)
		default:
			fmt.Fprintf(os.Stderr, "unknown event %q\n", event.Type)
		}
	}

	os.Exit(exitCode)

}

// newProvider picks the model vendor from POSEIDON_PROVIDER. When that is unset
// it uses the first vendor that has a key: OpenRouter, NVIDIA, then Gemini.
func newProvider(getenv func(string) string) (core.Provider, error) {
	nvidiaKey := getenv("NVIDIA_API_KEY")
	if nvidiaKey == "" {
		nvidiaKey = getenv("API_KEY_1")
	}

	name := getenv("POSEIDON_PROVIDER")
	if name == "" {
		switch {
		case getenv("OPENROUTER_API_KEY") != "":
			name = "openrouter"
		case nvidiaKey != "":
			name = "nvidia"
		case getenv("GEMINI_API_KEY") != "":
			name = "gemini"
		default:
			name = "openrouter"
		}
	}

	switch name {
	case "openrouter":
		key, model := getenv("OPENROUTER_API_KEY"), getenv("OPENROUTER_MODEL")
		if key == "" || model == "" {
			return nil, errors.New("OPENROUTER_API_KEY or OPENROUTER_MODEL is not set")
		}
		return provider.NewOpenRouterProvider(model, key), nil
	case "nvidia":
		if nvidiaKey == "" {
			return nil, errors.New("NVIDIA_API_KEY (or API_KEY_1) is not set")
		}
		model := getenv("NVIDIA_MODEL")
		if model == "" {
			model = defaultNvidiaModel
		}
		return provider.NewNvidiaProvider(model, nvidiaKey), nil
	case "gemini":
		key, model := getenv("GEMINI_API_KEY"), getenv("GEMINI_MODEL")
		if key == "" {
			return nil, errors.New("GEMINI_API_KEY is not set")
		}
		if model == "" {
			model = defaultGeminiModel
		}
		return provider.NewGeminiProvider(model, key), nil
	default:
		return nil, fmt.Errorf("unknown POSEIDON_PROVIDER %q (use openrouter, nvidia or gemini)", name)
	}
}

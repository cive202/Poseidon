# The Code, Explained

This program is a small **AI agent** written in Go. You give it a task in the terminal. It sends the task to an AI model, runs any tools the model asks for, sends the results back, and repeats until the model has an answer.

A model can only produce text; it cannot open files itself. The agent is the program around the model that does the real work on its behalf.

## 1. The big picture

```
cmd/agent/main.go          Starts everything and prints events
        |
        v
internal/core/             The agent loop and the shared data types
     |          |
     v          v
internal/provider/         internal/tools/
Talks to the AI model      Does things on your computer
```

| Folder | Job | Knows nothing about |
|---|---|---|
| `cmd/agent` | Read settings, start the agent, print what happens | How the loop works |
| `internal/core` | Run the loop, keep the history, count tokens | Which AI company or which tools are in use |
| `internal/provider` | Convert between our format and each company's format | The loop and the tools |
| `internal/tools` | Define and run tools | The AI model |

The main design idea is that **`core` does not import the other packages**. It only defines two interfaces, in `internal/core/provider.go`:

```go
type Provider interface {
    Complete(ctx context.Context, request CompletionRequest) (CompletionResponse, error)
}

type ToolExecutor interface {
    Definations() []ToolDefination
    Execute(ctx context.Context, name string, input json.RawMessage) (content string, isError bool)
}
```

Anything with these methods can be plugged in. That is why you can change the AI company without touching the loop. (`Defination` is a misspelling of "definition" used throughout the code.)

## 2. One run, step by step

Suppose you run this from the project folder:

```bash
go run ./cmd/agent "read go.mod and tell me the Go version"
```

1. `main.go` joins the arguments into one task string and reads the API key and model name.
2. The agent starts its history with one user message: your task.
3. It sends the system prompt, history and tool list to the model.
4. The model replies: "call `read_file` with `{"file_path": "go.mod"}`". The stop reason is `tool_use`.
5. The agent runs `read_file` and adds the file's text to the history.
6. It sends the whole history to the model again.
7. The model answers in text. The stop reason is `end_turn`.
8. The agent emits a `run_end` event, and `main.go` prints the answer.

One **turn** is one model reply plus any tools it asked for, so this run takes two turns. The model remembers nothing between calls, so the full history is sent every time.

## 3. The shared types: `internal/core/types.go`

These are the program's common language. They are "neutral", meaning they belong to no particular AI company.

| Type | Meaning |
|---|---|
| `Role` | Who is speaking: `user` or `assistant` |
| `ContentBlock` | One piece of a message |
| `Message` | A role plus a list of content blocks |
| `ToolDefination` | A tool's name, description and input format, shown to the model |
| `CompletionRequest` | Everything sent to the model |
| `CompletionResponse` | Everything that comes back |
| `StopReason` | Why the model stopped |
| `Usage` | Tokens used |

A `ContentBlock` is one of three kinds:

| Kind | Meaning | Main fields |
|---|---|---|
| `text` | Ordinary text | `Text` |
| `tool_use` | The model asks for a tool | `ID`, `Name`, `Input` |
| `tool_result` | Our reply with the output | `ToolUseID`, `Content`, `IsError` |

The result's `ToolUseID` must equal the request's `ID`. That is how the model matches each answer to its question.

`Input` is a `json.RawMessage`: JSON that has not been decoded yet. Each tool expects different input, so `core` passes it along and lets the tool decode it.

## 4. The agent loop: `internal/core/agent.go`

This is the heart of the project. In simplified form, `Run` does this:

```
history = [your task]

repeat up to MaxTurns times:
    response = ask the model
    add response to history

    if the model finished:      emit run_end and stop
    if the output was cut off:  emit an error and stop

    for each tool the model asked for:
        run it
        save the result
    add the results to history

emit run_end with reason "budget"
```

### Events and channels

`Run` returns `<-chan AgentEvent`. A **channel** is a pipe between two parts of a Go program running at the same time. The loop runs in a goroutine (a lightweight thread) and puts events in; `main.go` takes them out and prints them.

| Event | When it is sent |
|---|---|
| `tool_call` | Just before a tool runs |
| `tool_result` | After a tool finishes |
| `turn_end` | After each model reply, before any tools run |
| `run_end` | The run finished, hit its budget, or was cancelled |
| `error` | Something failed |
| `text_delta` | Defined for live streaming, but never sent yet |

Because the loop only emits events and never prints, a web interface could later use the same loop unchanged.

### Details worth noticing

- `defer close(out)` closes the channel however the loop ends. That is what lets the `for event := range ...` loop in `main.go` finish.
- `recover()` turns a crash inside the loop into an `error` event.
- `MaxTurns` stops a confused model from looping forever. `main.go` sets it to 10.
- A failed tool does not end the run. The error text goes back to the model so it can try something else.

## 5. The providers: `internal/provider/`

Each AI company expects different JSON. A provider is a translator, and `Complete` always follows the same path:

```
neutral request -> toWire -> JSON -> HTTP POST -> JSON -> fromWire -> neutral response
```

"Wire" means the format sent over the network.

| | Anthropic | OpenRouter (OpenAI style) |
|---|---|---|
| System prompt | Its own `system` field | First message, with role `system` |
| Tool request | A block inside the content | A separate `tool_calls` list |
| Tool input | A JSON object | JSON packed inside a string |
| Tool results | Blocks in one user message | One `tool` message per result |
| API key header | `x-api-key` | `Authorization: Bearer ...` |

- `anthropic_provider.go` is a nearly direct copy, because our neutral types resemble Anthropic's format.
- `openrouter_provider.go` has more to do. `messagesToOpenRouter` may turn one of our messages into several of theirs.
- `gemini_provider.go` talks to Google's `generateContent` API. Gemini attaches a secret "thought signature" to its replies and rejects the next request if it does not get it back, so `ContentBlock` has a `Signature` field that carries it through the history untouched.
- `provider.go` defines a shared `Error` type. It marks errors such as 429 (too many requests) as `Retryable`, but nothing retries yet.

Both files contain a line like this:

```go
var _ core.Provider = (*AnthropicProvider)(nil)
```

It does nothing when the program runs. It makes the compiler check that the type really satisfies the interface.

## 6. The tools: `internal/tools/`

**`tool.go`** says what a tool is: something that can describe itself (`Defination`) and run (`Execute`). `Env` carries shared settings, currently just the working folder.

**`registry.go`** holds all the tools. It looks a tool up by name and runs it. It also remembers the order they were added, because Go maps have no fixed order and a stable list helps AI companies cache repeated requests.

**`read_file.go`** is the only tool so far. It:
1. decodes the input to get `file_path`;
2. checks that the path is allowed;
3. reads the file, refusing anything over 1 MB.

**`path.go`** contains `ResolvePath`, the safety check. It turns the path into a full path and rejects it if it falls outside the working folder, so `../../secret` and `/etc/passwd` are refused.

## 7. The entry point: `cmd/agent/main.go`

It connects the pieces:

```go
registry := tools.NewRegistry(tools.Env{CWD: cwd}, tools.NewReadFileTool())
agent := core.NewAgent(
    llm, // chosen by newProvider: OpenRouter, NVIDIA or Gemini
    registry,
    system,
    core.Budget{MaxTurns: 10},
)
```

Passing parts in like this, rather than having the agent create them, is called **dependency injection**. It makes parts easy to swap or replace with fakes in tests.

The final answer goes to standard output and progress goes to standard error, so `go run ./cmd/agent "..." > answer.txt` saves only the answer.

### How Ctrl-C works

`signal.NotifyContext` creates a **context**, Go's standard way to say "stop now". The same `ctx` is passed to the loop, every HTTP request and every tool. Ctrl-C cancels it, the current HTTP request stops, and the loop ends with reason `aborted`. `read_file` receives `ctx` but does not check it, which matters little for such a short operation.

## 8. Running it

You need Go 1.27.1 or newer and an OpenRouter or Gemini key.

```bash
export OPENROUTER_API_KEY="your-key"
export OPENROUTER_MODEL="a-model-name-from-openrouter"
go run ./cmd/agent "read go.mod and tell me the Go version"
```

To use NVIDIA instead, set `NVIDIA_API_KEY` (`API_KEY_1` also works). `NVIDIA_MODEL` is optional and defaults to `nvidia/nemotron-3-ultra-550b-a55b`. NVIDIA uses the same format as OpenRouter, so both share `openrouter_provider.go`.

With several keys set, the order is OpenRouter, NVIDIA, Gemini. Set `POSEIDON_PROVIDER` to `openrouter`, `nvidia` or `gemini` to choose yourself.

To use Gemini, set its key. `GEMINI_MODEL` is optional and defaults to `gemini-3.8-flash`.

```bash
export GEMINI_API_KEY="your-key"
go run ./cmd/agent "read go.mod and tell me the Go version"
```

The program also loads `.env` from the folder you run it in. Real environment variables win over the file. Names in the file can be in any case, so `Gemini_API_KEY` works as `GEMINI_API_KEY`.

## 9. What is missing or broken

**Not built yet**
- Live text streaming
- Token, time and cost budgets
- The other four tools: write file, list folder, run shell, HTTP GET
- A way to choose Anthropic: the provider exists, but `newProvider` in `main.go` only offers OpenRouter, NVIDIA and Gemini
- The `run` subcommand, and printing token usage after Ctrl-C
- Tests for the agent loop, the tools and the Anthropic provider

**Known bugs**

| Where | Problem |
|---|---|
| `openrouter_provider.go`, `stopReasonFromOpenRouter` | If a reply is cut off but contains a tool call, the tool can still run |
| `openrouter_provider.go`, `messagesToOpenRouter` | `IsError` is dropped, so the model is not told that a tool failed |
| `openrouter_provider.go`, `fromWire` | A tool call with empty arguments ends the run with an error |
| `path.go`, `ResolvePath` | Checks only the path text, so a symbolic link inside the folder can lead outside it |
| `anthropic_provider.go`, `Complete` | If a successful reply cannot be decoded, the real cause is hidden |

`COMMUNITY_QUESTIONS.md` lists older bugs that appear to be fixed already.

## 10. Suggested reading order

1. `internal/core/types.go`: learn the vocabulary
2. `internal/core/provider.go`: the two interfaces
3. `internal/core/agent.go`: the loop
4. `internal/tools/read_file.go`: a complete tool
5. `cmd/agent/main.go`: how it all connects
6. `internal/provider/anthropic_provider.go`, then `openrouter_provider.go`

As a first exercise, try adding a `list_dir` tool. Copy the structure of `read_file.go`, then add the new tool to `NewRegistry` in `main.go`. The loop and the providers need no changes.

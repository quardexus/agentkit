# Quardexus AgentKit

[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: BSD 3-Clause](https://img.shields.io/badge/License-BSD--3--Clause-blue.svg)](LICENSE)

**AgentKit** is a host-neutral Go SDK for discovering, resuming, inspecting, and controlling coding-agent CLIs across Windows, macOS, and Linux. It is used by [Multidex](https://github.com/quardexus/multidex) and designed to remain independent of [Dexus](https://github.com/quardexus/dexus) so hosts can adopt either module on separate release cycles.

```go
import "github.com/quardexus/agentkit"
```

## Capabilities

| Agent | Discovery | Model Catalog | Explicit Effort | Exact Native Resume | On-Demand Compaction | Transcript History (`ReadHistory`) |
| --- | :---: | :---: | :---: | :---: | :---: | :---: |
| **Claude Code** (`claude`) | CLI | Yes (`claude-initialize`) | Yes (`--effort`) | Yes (`--session-id` / `--resume`) | Yes (`/compact`) | Yes (JSONL `archive` + `resume_branch`) |
| **Codex** (`codex`) | CLI + GUI / app-server | Yes (`codex-app-server`) | Yes (native `model/list`) | Yes (`exec resume <uuid>`) | Yes (`thread/compact/start`) | Yes (JSONL `archive`) |
| **Antigravity** (`agy`) | CLI + GUI | Yes (`agy-models` + `/model`) | Yes (`--effort`) | Yes (`--conversation <uuid>`) | Yes (`/compact`) | Metadata catalog only |
| **Cursor** (`cursor-agent`) | CLI + GUI | — | — | Yes (`--resume <uuid>`) | Yes (`/summarize`) | Metadata catalog only |

Key design guarantees:

- **Fail-closed argv construction**: session IDs must be canonical lowercase UUIDs; session pickers (`--continue`, `--last`, `--fork-session`, `--ephemeral`, etc.) are rejected to prevent accidental cross-session or argv injection.
- **Read-only discovery and catalogs**: listing sessions never spawns inference, never mutates native stores, never opens SQLite databases, and never follows symlinks outside the configured store.
- **Structured diagnostics**: `ClassifySessionFailure` and `IsNonFatalDiagnostic` separate real session failures (`id_mismatch`, `not_found`, `in_use`) from non-fatal CLI configuration warnings (such as ignored Codex `config.toml` keys).
- **ACP v1 client & official ACP Registry**: subpackages `github.com/quardexus/agentkit/acp` (JSON-RPC 2.0 stdio client, workspace-confined `fs/*`/`terminal/*` callbacks, permission enforcement, `acptest` mock agent & mock SSE LLM server) and `github.com/quardexus/agentkit/acpregistry` (embedded snapshot of `https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json`, `~/.jetbrains/acp.json` overrides, fast non-network detection deduplicated with native CLIs). Periodically refresh `acpregistry/registry.json` from the official registry URL.
- **Typed Codex app-server client**: subpackage `github.com/quardexus/agentkit/codexapp` provides a JSON-RPC over JSONL client with turn control, compaction, token usage, config-warning parsing, and process-tree lifecycle management.

## Installation

```bash
go get github.com/quardexus/agentkit@v0.1.21
```

Requires **Go 1.25+**.

## Quick Start

### 1. Discover an Installed CLI and Query Its Native Model Catalog

```go
definition, _ := agentkit.DefaultCatalog().ByID("codex")
installation := agentkit.Detect(ctx, definition)
if installation.Detected && agentkit.SupportsModelDiscovery(installation.Kind) {
	catalog, err := agentkit.ListModels(ctx, installation)
	// Render catalog.Models[i].Name and pass catalog.Models[i].ID to --model.
	// The host owns refresh timing, caching, and safe error display.
	_ = catalog
	_ = err
}
```

Use `DescribeModel(ctx, installation, requestedModel)` to inspect per-model `supports_effort`, `supported_efforts`, and `default_effort`. Probes honor context cancellation with a 20-second bound, start in an isolated temporary directory, and never invent static fallback catalogs.

### 2. Create and Resume Native Sessions Safely

```go
id, _ := agentkit.NewNativeSessionID(kind) // preallocated for Claude Code
argv, err := agentkit.TurnArgv(agentkit.TurnArgvOptions{
	Kind:   kind,
	NewID:  id, // or ResumeID: storedID (validated via ValidateNativeID)
	Model:  modelID,
	Effort: "high", // optional; validated via ValidateModelEffort / ValidateEffort
	Flags:  hostPolicyFlags,
})

observer := agentkit.NewSessionObserver(kind)
// Feed stdout lines into observer.Observe(line) and persist the CLI-assigned ID immediately.

err = agentkit.ClassifySessionFailure(kind, stderr, observer.IDs(), expectedID)
// errors.Is(err, agentkit.ErrNativeSessionBusy)        -> retry once holder exits
// errors.Is(err, agentkit.ErrNativeSessionUnavailable) -> retire ID and start fresh
```

The prompt is always delivered over `stdin`.

| CLI | Create | Resume | ID Reported By |
| --- | --- | --- | --- |
| **Claude Code** | `Flags [--model M] --session-id <NewID>` | `Flags [--model M] --resume <id>` | `session_id` on `system` / `result` frames |
| **Codex CLI** | `exec Flags [--model M] -` | `exec resume Flags [--model M] <id> -` | `thread.started.thread_id` in `--json` output |
| **Antigravity CLI** | `Flags [--model M]` | `Flags [--model M] --conversation <id>` | `conversation_id` in `stream-json` output |
| **Cursor CLI** | `Flags [--model M]` | `Flags [--model M] --resume <id>` | `session_id` in `stream-json` frames |

### 3. Inspect Native Session Catalogs and Paged History

```go
archive, err := agentkit.OpenDefaultNativeArchive(installation)
catalog, err := archive.ListSessions(ctx, agentkit.NativeSessionListOptions{
	Limit: 50, // pass catalog.NextCursor on subsequent pages
})
ref := catalog.Sessions[0].Ref
descriptor, err := archive.DescribeSession(ctx, ref)

// Optional on-demand transcript paging (Claude and Codex JSONL stores):
page, err := archive.ReadHistory(ctx, ref, agentkit.NativeHistoryOptions{
	Limit:    50,
	MaxBytes: 512 << 10,
	// View: agentkit.NativeHistoryResumeBranch, // Claude active parentUuid chain
})
for _, item := range page.Items {
	for _, block := range item.Blocks {
		if block.TextRef != "" {
			window, _ := archive.ReadRecord(ctx, ref, block.TextRef, 0, 64<<10)
			_ = window.Text
		}
	}
}
```

### 4. Explicit Permissions and Reasoning Effort

`SpawnOpts.Permissions` and `TurnArgvOptions.Permissions` carry explicit native policy without mutating global CLI settings:

- **Codex**: `Sandbox` (`read-only`, `workspace-write`, `danger-full-access`) and `ApprovalPolicy` (`untrusted`, `on-request`, `on-failure`, `never`), forwarded on both initial and resumed turns.
- **Claude Code**: `Mode` (e.g. `acceptEdits`, `bypassPermissions`).
- **Antigravity CLI**: `Sandbox` (`workspace-write`, `danger-full-access`) and `SkipPermissions`.

Unsupported combinations fail closed before launching a subprocess.

## Package Layout

```text
.
├── catalog.go                  # Stable agent IDs, surfaces, and default catalog
├── detect.go / detector.go     # Cross-platform CLI & GUI binary/launcher detection
├── models.go / model_describe.go # Live read-only native model & effort discovery
├── effort.go / permissions.go  # Native effort and permission flag validation
├── nativesession.go            # Fail-closed TurnArgv, compaction, ID observer & failure classification
├── nativearchive*.go           # Read-only paged session catalogs and JSONL history readers
├── codex_diagnostics.go        # Non-fatal diagnostic classification (e.g. config.toml warnings)
├── commandlaunch*.go           # Windows/Unix process launch & cleanup helpers
├── codexapp/                   # Codex app-server JSON-RPC over JSONL client
└── CHANGELOG.md                # Release history
```

## Testing

```bash
go vet ./...
go test ./...
go build ./...
```

To run optional live discovery probes against locally installed CLIs without starting inference:

```bash
AGENTKIT_MODEL_DISCOVERY_LIVE=1 go test . -run TestLiveModelDiscovery -count=1 -v
```

## ACP child environment

ACP launches start with a small operating system environment for executable
lookup, home and application directories, temporary files, locale and TLS
certificate paths. Set `acp.Options.Env` to pass provider settings or credentials
explicitly to the agent. Those values are separate from `acp.Policy.TerminalEnv`,
which extends the environment for terminal callbacks. A terminal request may
override a variable in its own process. Only grant terminal access to a trusted
agent. Use `ReadOnly` or `NoTools` when the host must refuse execution and writes.

## License

[BSD 3-Clause](LICENSE) © Quardexus

See [Contributing](CONTRIBUTING.md) for the contributor license agreement.

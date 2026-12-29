# AgentKit 0.1.21

- Fix the Codex app-server working directory test on macOS. A child can report the resolved path of the same temporary directory. The test now compares directory identities, with coverage for aliases, distinct paths and missing paths.
- Update the ACP client version and installation example. Process launch behavior is unchanged.

# AgentKit 0.1.20

- ACP processes receive a minimal host environment. Use `Options.Env` for agent settings and `Policy.TerminalEnv` for terminal settings. File reads now handle large line limits safely.
- Never let `cmd.exe` read the arguments of an agent as commands. `Installation.Program` returns what to start: Windows package managers install agents as `.cmd` files, and an argument such as `model&calc` ran a second command there. The launchers of npm, pnpm and yarn are read for the program they start; an unknown batch file is started only with arguments of plain letters and otherwise reports `ErrBatchLauncher`. Detection, model lists, `codexapp` and `acp` use it.
- An ACP client owns everything its agent starts: `Close` ends the whole process tree and no longer waits for a helper that keeps the pipes open. On Windows neither the agent nor its terminal commands open a console window.

# AgentKit 0.1.18

- Remove discontinued **Gemini CLI** (`gemini` / `gemini-cli`) from `DefaultCatalog()` and the embedded ACP Registry snapshot (45 agents). Google migrated individual Gemini Code Assist users to Antigravity (`agy`).
- Add `acpregistry.IsRetiredAgent` and filter discontinued agent IDs from both embedded registry definitions and custom `~/.jetbrains/acp.json` overrides.

# AgentKit 0.1.17

- Add `github.com/quardexus/agentkit/acp`: full Agent Client Protocol (ACP v1) JSON-RPC 2.0 over stdio client (`initialize`, `authenticate`, `logout`, `session/new`, `session/load`, `session/resume`, `session/list`, `session/prompt`, `session/cancel`, `session/set_mode`, `session/set_config_option`, `session/close`), workspace-confined `fs/*` and `terminal/*` callbacks gated by host permissions, `-32000` `ErrAuthRequired` classification, `OnDispatch`/`InputNotSent` proof, and `acptest` deterministic mock agent + mock OpenAI/Anthropic SSE server.
- Add `github.com/quardexus/agentkit/acpregistry`: embedded official ACP Registry snapshot (`https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json`, 46 agents), `~/.jetbrains/acp.json` loader, fast non-network host detection, and deduplication against canonical native CLI IDs (`claude`, `agy`, `codex`, `cursor`).
- Add uniform `agentkit.Driver` contract (`driver.go`, `acp/driver.go`) and `ProtocolACP`.
- Fix `JoinNativeArchives` (`nativearchive_join.go`) so `ReadHistory` and `ReadRecord` delegate to the resolved source archive instead of returning `ErrNotSupported`.

# AgentKit 0.1.16

- Rename the Windows private launcher desktop to `AgentKitHidden` and neutralize CLI diagnostic source descriptions for standalone SDK distribution.
- Add `.gitignore`, clean `.gitattributes`, and ensure consistent SPDX/copyright headers across all Go source files.

# AgentKit 0.1.15

- Codex app-server client: a forced shutdown while Codex was still sending notifications could panic with a send on a closed channel; the notification channel now has one writer, which also closes it, and the stderr tail is a bounded, locked buffer.
- CLI version probes in `Detect`, `DetectOnPath` and the `Detector` share one five-second bound: starting a CLI on a loaded Windows machine can take more than two seconds, which returned an empty version.

# AgentKit 0.1.14

- Restore optional on-demand history for Claude and Codex JSONL transcripts: `ReadHistory` (archive view, Claude `resume_branch`) and `ReadRecord` (`raw_ref` byte windows, `text_ref` UTF-8 text windows). The catalog advertises it as `Capabilities.ReadHistory`; listing still reads metadata only. Claude reads the resumable copy DescribeSession selects; a Codex transcript naming another session is not served.
- History cursors pin the indexed byte extent, so paging survives appended turns and a rewritten prefix reports `ErrNativeHistoryChanged`. Antigravity and Cursor history stays `ErrNotSupported`; no SQLite reader returns.
- Describe on-demand context compaction per native kind with `NativeCompactionFor`: Claude `/compact [instructions]`, Antigravity CLI `/compact` and Cursor CLI `/summarize` run as the print-mode prompt; Codex uses app-server `thread/compact/start`. The catalog advertises it as `Capabilities.CanCompact`.
- Add `TurnArgvOptions.Prompt`, the final argv word of a resumed print-mode turn, where these CLIs accept slash commands. Antigravity receives it as `--print=<prompt>`; option-like, multi-line and Codex prompts are rejected.
- Add Codex app-server `CompactThread`, `ThreadCompacted` and `ThreadTokenUsage` (last call, totals and model context window) helpers. `ThreadCompacted` recognizes the completed `contextCompaction` item, the only proof Codex 0.160 sends, and the older `thread/compacted` notice. Existing turns and arguments are unchanged.
- Keep Codex app-server transport open when request encoding is cancelled before writing.
- Classify non-fatal Codex `config.toml` unrecognized-setting warnings via `IsNonFatalDiagnostic` and parse `configWarning` notifications in `codexapp.ParseConfigWarning`.

# AgentKit 0.1.13

- Resume Claude conversations whose transcript exists in several project folders, e.g. one per drive-letter and UNC spelling of the same workspace. The catalog uses the copy in the folder Claude Code reads for the session workspace; DescribeSession first verifies that this copy contains the last entry of every other copy.
- Report remaining conflicts as `ErrNativeSessionAmbiguous` instead of the misleading `ErrNativeArchiveIO`. That error now means a real read failure only. Copies are never merged, moved or rewritten.

# AgentKit 0.1.12

- Verify native working-directory identity through the filesystem so mapped Windows drives, UNC paths and directory links can name the same workspace.
- Require accessible absolute directories and preserve rejection of different, missing and unverifiable workspaces; session identity checks remain independent.

# AgentKit 0.1.11

- Keep bounded, five-minute metadata snapshots for native catalog pagination. Active conversations no longer invalidate subsequent pages of an older-session search.
- Refresh catalog metadata on a new search and re-read the selected session before resume. No transcript cache, SQLite dependency or duplicate message storage is added.
- Preserve cancellation, profile/cursor boundaries, caller isolation and catalog refresh after native activity.

# AgentKit 0.1.10

- Simplify native session discovery to metadata-only catalogs; preserve exact native resume, ID observation and existing host-owned bindings.
- Remove SQLite and external transcript parsing, snapshots and body-window readers. Built-in `ReadHistory` and `ReadRecord` return `ErrNotSupported`; public interfaces and DTOs remain source-compatible for legacy host data.
- Keep lightweight Claude/Codex metadata and Antigravity filename/GUI-summary catalogs. Unknown original workspaces stay unknown; hosts must retain or explicitly supply the working directory for attachment.
- Expose Cursor CLI filename identities conservatively without claiming verified main-session resume. Cursor IDE catalogs are unsupported without database reading; normal existing native bindings are unaffected.
- Cover metadata-only behavior, immutable source files, profile identity, bounded parsing, cancellation, pagination and concurrency with deterministic fixtures.

# AgentKit 0.1.9

- Add a read-only native archive API alongside the existing Provider, Session and Attach contracts. Session identity includes its physical profile; listing, retained-history reading and exact resume are separate capabilities.
- Read Claude and Codex session stores with stable snapshots, cursors, branch/compaction metadata and UTF-8 byte windows for large records. Preserve reasoning, tool calls/results, attachments and unknown native records without replaying them.
- Read Antigravity full/chunked transcripts and native SQLite step archives. Keep encrypted or unavailable sources visible with accurate capabilities and coverage instead of silently omitting them.
- Read Cursor CLI protobuf/blob stores and IDE SQLite/WAL conversation stores, including retained compaction history. Missing blobs and unsupported formats report incomplete coverage.
- Preserve legacy launch/resume interfaces. Archive reads never start inference, select a recent conversation or mutate the provider's store.
- Cover pagination, changing snapshots, large records, branches, profile boundaries and SQLite/WAL formats with deterministic and race tests.

# AgentKit 0.1.8

- Add read-only selected-model discovery with explicit effort capabilities through `DescribeModel`.
- Resolve Antigravity CLI models and aliases with `/model`, then query `/effort` for the resolved ID. Empty selection reports the native default without changing it or starting an agent turn.
- Gate slash reports on CLI 1.1.11 or newer, bound output and duration, honor cancellation, and return sanitized discovery failures for unknown or malformed metadata.
- Preserve existing native model lists and transport arguments; hosts own caching and per-model admission policy.

# AgentKit 0.1.7

- Add Cursor CLI native session addressing by canonical UUID, stream-json session ID observation and conservative unknown-chat failure classification.
- Expose Cursor `CanResume` without changing executable discovery or adding effort support or permission grants.
- Cover create/resume arguments, recency rejection, identity mismatch and unrelated diagnostics with deterministic tests. Cursor contracts come from official documentation; no live Cursor inference was run, and unknown-chat stderr formatting remains provisional.

# AgentKit 0.1.5

- Add explicit reasoning effort for Claude, AGY, Codex CLI and Codex app-server.
- Preserve native model effort metadata and discover Codex GUI models through its own app-server runtime.
- Add typed native permissions; apply Codex sandbox and approval policy to resumed turns as well as initial turns.
- Reject unsupported transports and invalid values before dispatch; empty values inherit native defaults.

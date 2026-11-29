// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Native sessions are conversations a CLI agent keeps in its own store, so a
// host can run one print-mode process per turn and append only the new input.
// This file holds the host-neutral protocol knowledge: how each CLI names,
// creates, resumes and reports a session, and what a failed resume looks like.
// Hosts own persistence, prompts, deltas and every policy decision; AgentKit
// never stores, lists or deletes a native session.

var (
	// ErrNativeSessionBusy means another process holds the session. The same
	// id may be retried once that process has exited.
	ErrNativeSessionBusy = errors.New("native session is in use by another process")
	// ErrNativeSessionUnavailable means the id cannot continue the
	// conversation: it is unknown or unreadable, or the CLI answered from a
	// different session. The host retires the id and starts a new session.
	ErrNativeSessionUnavailable = errors.New("native session cannot be resumed")
	// ErrInvalidNativeSessionID rejects an id that is not a canonical UUID.
	// Ids read back from host storage end up in argv, so this is an injection
	// guard as much as a format check.
	ErrInvalidNativeSessionID = errors.New("native session id is not a canonical UUID")
	// ErrInvalidNativeTurn rejects turn options that would not address exactly
	// the intended session.
	ErrInvalidNativeTurn = errors.New("invalid native session turn")
)

// SupportsNativeSessions reports whether a CLI kind can be resumed by an id the
// host recorded: Claude Code, Codex CLI, Cursor CLI and Antigravity CLI.
func SupportsNativeSessions(kind Kind) bool {
	return kind == KindClaude || kind == KindCodex || kind == KindAgyCLI || kind == KindCursor
}

// NewNativeSessionID preallocates the id of a new session when the CLI lets
// the host choose it. Only Claude Code does (a random UUIDv4 for --session-id),
// which lets the host persist the id before launch. The other supported CLIs assign
// their own id, reported through a SessionObserver, and return false.
func NewNativeSessionID(kind Kind) (string, bool) {
	if kind != KindClaude {
		return "", false
	}
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), true
}

// ValidateNativeID accepts only a canonical (lowercase, hyphenated, non-nil)
// UUID for a supported kind. All supported CLIs report UUIDs. Codex would also take
// a thread name and silently start a new thread when no name matches, so names
// are never valid here.
func ValidateNativeID(kind Kind, id string) error {
	if !SupportsNativeSessions(kind) {
		return ErrNotSupported
	}
	if !canonicalUUID(id) {
		return ErrInvalidNativeSessionID
	}
	return nil
}

func canonicalUUID(id string) bool {
	if len(id) != 36 || id == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	for i := 0; i < len(id); i++ {
		switch c := id[i]; i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}

// TurnArgvOptions describes one print-mode turn. At most one of NewID and
// ResumeID is set. NewID (Claude only) creates the session under a
// preallocated id. ResumeID continues a recorded session. With neither set,
// Codex, Cursor or Antigravity creates a session and reports its id. Flags are the
// host's own policy flags in the CLI's syntax, for this call's form (create
// or resume); TurnArgv adds the model and the session addressing.
type TurnArgvOptions struct {
	Kind        Kind
	NewID       string
	ResumeID    string
	Model       string
	Effort      string // empty preserves native defaults; applied on both create and resume
	Permissions Permissions
	Flags       []string
	// Prompt, when set, is the turn's prompt as the final argv word instead of
	// stdin. Print-mode CLIs run a slash command (NativeCompaction.Command)
	// only from argv. Claude Code, Cursor and Antigravity CLI; Codex exec
	// reads its prompt from stdin.
	Prompt string
}

// NativeCompaction is a CLI's own on-demand compaction of a native session:
// it summarizes the history in place so the same session continues smaller.
type NativeCompaction struct {
	// Command is the slash command a print-mode resume runs as its argv
	// Prompt. It is empty when compaction goes through the Codex app-server.
	Command string
	// Instructions reports that text after Command steers what the summary
	// keeps (Claude Code). Antigravity would answer such text as a new message
	// after compacting, so hosts send its Command alone.
	Instructions bool
	// AppServer means thread/compact/start on a resumed app-server thread,
	// proven by its contextCompaction item (codexapp.ThreadCompacted).
	AppServer bool
}

// NativeCompactionFor reports how a native session of kind is compacted on
// demand: Claude Code /compact, Antigravity CLI /compact (1.3.5+), Cursor CLI
// /summarize (alias /compress) and Codex thread/compact/start.
func NativeCompactionFor(kind Kind) (NativeCompaction, bool) {
	switch kind {
	case KindClaude:
		return NativeCompaction{Command: "/compact", Instructions: true}, true
	case KindAgyCLI:
		return NativeCompaction{Command: "/compact"}, true
	case KindCursor:
		return NativeCompaction{Command: "/summarize"}, true
	case KindCodex, KindCodexGUI:
		return NativeCompaction{AppServer: true}, true
	}
	return NativeCompaction{}, false
}

// TurnArgv returns the argv, without the executable, for one turn whose prompt
// the host writes to stdin:
//
//	claude: Flags [--model M] (--session-id NewID | --resume ResumeID)
//	codex:  exec [resume] Flags [--model M] [ResumeID] -
//	agy:    Flags [--model M] [--conversation ResumeID]
//	cursor: Flags [--model M] [--resume ResumeID]
//
// Flags that would pick a session by recency or through a picker (--continue,
// --last, --all, and -c where it means --continue) are always rejected, and
// so are forks, disabled persistence, a second copy of the addressing or model
// flags, and "--". A Codex resume also rejects the exec options that
// `codex exec resume` does not accept. Codex, Cursor and Antigravity report their id
// only in machine output, so Codex Flags must include --json; Cursor and
// Antigravity Flags must include --output-format stream-json.
func TurnArgv(o TurnArgvOptions) ([]string, error) {
	cli, ok := nativeCLIs[o.Kind]
	if !ok {
		return nil, ErrNotSupported
	}
	resume := o.ResumeID != ""
	switch {
	case o.NewID != "" && resume:
		return nil, fmt.Errorf("%w: set NewID or ResumeID, not both", ErrInvalidNativeTurn)
	case resume:
		if err := ValidateNativeID(o.Kind, o.ResumeID); err != nil {
			return nil, fmt.Errorf("%w: resume id: %w", ErrInvalidNativeTurn, err)
		}
	case o.NewID != "":
		if o.Kind != KindClaude {
			return nil, fmt.Errorf("%w: %s assigns its own session id", ErrInvalidNativeTurn, o.Kind)
		}
		if err := ValidateNativeID(o.Kind, o.NewID); err != nil {
			return nil, fmt.Errorf("%w: new id: %w", ErrInvalidNativeTurn, err)
		}
	case o.Kind == KindClaude:
		// Without a preallocated id the host could not persist the session
		// before launch, so a canceled first turn would orphan it.
		return nil, fmt.Errorf("%w: claude needs a preallocated NewID", ErrInvalidNativeTurn)
	}
	if strings.HasPrefix(o.Model, "-") || strings.ContainsAny(o.Model, "\x00\r\n") {
		return nil, fmt.Errorf("%w: model must be a plain model id", ErrInvalidNativeTurn)
	}
	if o.Prompt != "" {
		if o.Kind == KindCodex {
			return nil, fmt.Errorf("%w: codex exec reads its prompt from stdin", ErrInvalidNativeTurn)
		}
		// A leading dash would be parsed as an option, not as the prompt.
		if strings.HasPrefix(o.Prompt, "-") || strings.ContainsAny(o.Prompt, "\x00\r\n") {
			return nil, fmt.Errorf("%w: an argv prompt must be one line that does not start with '-'", ErrInvalidNativeTurn)
		}
		// Antigravity's -p/--print takes the prompt as its value; TurnArgv sets it.
		if o.Kind == KindAgyCLI && slices.ContainsFunc(o.Flags, agyPrintFlag) {
			return nil, fmt.Errorf("%w: an Antigravity argv prompt is set by TurnArgv as --print", ErrInvalidNativeTurn)
		}
	}
	if err := cli.check(o.Kind, o.Flags, resume); err != nil {
		return nil, err
	}
	effortArgs, err := EffortArgs(o.Kind, o.Effort)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNativeTurn, err)
	}
	if o.Effort != "" && hasEffortFlag(o.Kind, o.Flags) {
		return nil, fmt.Errorf("%w: set Effort or a native effort flag, not both", ErrInvalidNativeTurn)
	}
	permissionArgs, err := PermissionArgs(o.Kind, o.Permissions)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNativeTurn, err)
	}

	argv := make([]string, 0, len(o.Flags)+6)
	if o.Kind == KindCodex {
		argv = append(argv, "exec")
		if resume {
			argv = append(argv, "resume")
		}
	}
	argv = append(argv, o.Flags...)
	if o.Model != "" {
		argv = append(argv, "--model", o.Model)
	}
	argv = append(argv, effortArgs...)
	argv = append(argv, permissionArgs...)
	switch o.Kind {
	case KindClaude:
		if resume {
			argv = append(argv, "--resume", o.ResumeID)
		} else {
			argv = append(argv, "--session-id", o.NewID)
		}
	case KindCodex:
		if resume {
			argv = append(argv, o.ResumeID)
		}
		argv = append(argv, "-")
	case KindAgyCLI:
		if resume {
			argv = append(argv, "--conversation", o.ResumeID)
		}
	case KindCursor:
		if resume {
			argv = append(argv, "--resume", o.ResumeID)
		}
	}
	switch {
	case o.Prompt == "":
	case o.Kind == KindAgyCLI:
		// Attached, so the prompt can never be taken for the next option.
		argv = append(argv, "--print="+o.Prompt)
	default:
		argv = append(argv, o.Prompt)
	}
	return argv, nil
}

// agyPrintFlag matches Antigravity's prompt-taking print flag in every spelling.
func agyPrintFlag(flag string) bool {
	name, _, _ := strings.Cut(flag, "=")
	return name == "-p" || name == "--print" || name == "--prompt"
}

// nativeFlag is one host flag a native turn must not carry, matched in every
// spelling the CLI's parser accepts ("--x", "--x=v", "-s", "-sV", "-s=V").
type nativeFlag struct {
	long  string
	short byte
	why   string
}

// nativeCLI is a CLI's argv grammar as far as session addressing goes.
type nativeCLI struct {
	// shortClusters: boolean short flags combine ("-pc" sets -c).
	shortClusters bool
	// singleDashLong: long flags may also be spelled with one dash.
	singleDashLong bool
	// words are subcommand tokens only TurnArgv may place.
	words []string
	// forbidden applies to every turn, resumeForbidden only to a resume.
	forbidden, resumeForbidden []nativeFlag
	// requiredFlag (with requiredValue, when it takes one) selects the
	// machine output a SessionObserver reads the session id from.
	requiredFlag, requiredValue string
}

const (
	whyRecency   = "selects a session by recency, not by the recorded id"
	whyAddress   = "session addressing is set by TurnArgv"
	whyPersist   = "a native session must be saved to be resumed"
	whyModel     = "set TurnArgvOptions.Model instead"
	whyNoResume  = "not accepted by `codex exec resume`"
	whyEndOfOpts = "ends option parsing, so the addressing would become prompt text"
)

// recencyFlags are rejected for every kind, whether or not the CLI knows them.
// continueShort is the short alias of --continue where one exists; Codex's -c
// is --config and stays allowed.
func recencyFlags(continueShort byte) []nativeFlag {
	return []nativeFlag{
		{long: "--continue", short: continueShort, why: whyRecency},
		{long: "--last", why: whyRecency},
		{long: "--all", why: "widens recency selection beyond the working directory"},
		{long: "--fork-session", why: "forks the session under a new id"},
	}
}

var nativeCLIs = map[Kind]nativeCLI{
	// Cursor's documented print transport reports session_id in stream-json.
	// --resume without an id and its -1 alias select by recency; only TurnArgv
	// may add --resume with the host's canonical UUID. A worktree changes cwd.
	// https://cursor.com/docs/cli/reference/parameters
	KindCursor: {
		shortClusters: true,
		words:         []string{"resume", "ls", "create-chat"},
		forbidden: append(recencyFlags(0),
			nativeFlag{long: "--resume", why: whyAddress},
			nativeFlag{long: "--model", why: whyModel},
			nativeFlag{long: "--worktree", short: 'w', why: "changes the native workspace"},
		),
		requiredFlag: "--output-format", requiredValue: "stream-json",
	},
	// Claude Code 2.1.280 (commander): -c/--continue, -r/--resume [id],
	// --session-id, --fork-session, --from-pr and --teleport pick sessions;
	// --bg with --resume continues or copies the session in the background.
	KindClaude: {
		shortClusters: true,
		forbidden: append(recencyFlags('c'),
			nativeFlag{long: "--resume", short: 'r', why: whyAddress},
			nativeFlag{long: "--session-id", why: whyAddress},
			nativeFlag{long: "--from-pr", why: "resumes a session linked to a pull request"},
			nativeFlag{long: "--teleport", why: "resumes a teleport session"},
			nativeFlag{long: "--bg", why: "continues or copies the session in a background process"},
			nativeFlag{long: "--background", why: "continues or copies the session in a background process"},
			nativeFlag{long: "--no-session-persistence", why: whyPersist},
			nativeFlag{long: "--model", why: whyModel},
		),
	},
	// codex-cli 0.156.0 (clap): every short exec option takes a value, so a
	// short flag is always the token's first letter. The resume list is the
	// exec option set minus `codex exec resume --help`; --worktree parses but
	// exec bails on it for a resume.
	KindCodex: {
		words: []string{"exec", "resume", "fork", "review"},
		forbidden: append(recencyFlags(0),
			nativeFlag{long: "--ephemeral", why: whyPersist},
			nativeFlag{long: "--model", short: 'm', why: whyModel},
		),
		resumeForbidden: []nativeFlag{
			{long: "--sandbox", short: 's', why: whyNoResume},
			{long: "--cd", short: 'C', why: whyNoResume},
			{long: "--color", why: whyNoResume},
			{long: "--add-dir", why: whyNoResume},
			{long: "--profile", short: 'p', why: whyNoResume},
			{long: "--oss", why: whyNoResume},
			{long: "--local-provider", why: whyNoResume},
			{long: "--approve-for-me", why: whyNoResume},
			{long: "--worktree", why: whyNoResume},
		},
		requiredFlag: "--json",
	},
	// agy 1.2.10 (Go): -c/--continue picks the most recent conversation;
	// --conversation <id> resumes. Its flag parser is not confirmed, so both
	// Go spellings are assumed: single-dash long names and combined shorts.
	KindAgyCLI: {
		shortClusters:  true,
		singleDashLong: true,
		forbidden: append(recencyFlags('c'),
			nativeFlag{long: "--conversation", why: whyAddress},
			nativeFlag{long: "--model", why: whyModel},
		),
		requiredFlag:  "--output-format",
		requiredValue: "stream-json",
	},
}

func (c nativeCLI) check(kind Kind, flags []string, resume bool) error {
	reject := func(token, why string) error {
		return fmt.Errorf("%w: %s must not pass %q: %s", ErrInvalidNativeTurn, kind, token, why)
	}
	for _, token := range flags {
		switch {
		case token == "--":
			return reject(token, whyEndOfOpts)
		case token == "-":
			return reject(token, "the prompt is read from stdin")
		case slices.Contains(c.words, token):
			return reject(token, "subcommands are set by TurnArgv")
		}
		for _, flag := range c.forbidden {
			if c.sets(token, flag) {
				return reject(token, flag.why)
			}
		}
		if resume {
			for _, flag := range c.resumeForbidden {
				if c.sets(token, flag) {
					return reject(token, flag.why)
				}
			}
		}
	}
	if c.requiredFlag != "" && !c.selects(flags, c.requiredFlag, c.requiredValue) {
		want := strings.TrimSpace(c.requiredFlag + " " + c.requiredValue)
		return fmt.Errorf("%w: %s needs %s: the session id is reported only in that output", ErrInvalidNativeTurn, kind, want)
	}
	return nil
}

// sets reports whether one argv token sets flag.
func (c nativeCLI) sets(token string, flag nativeFlag) bool {
	name, _, _ := strings.Cut(token, "=")
	if c.isLong(name, flag.long) {
		return true
	}
	if flag.short == 0 || len(name) < 2 || name[0] != '-' || name[1] == '-' {
		return false
	}
	if name[1] == flag.short {
		return true // "-c", "-cVALUE", "-c=VALUE"
	}
	return c.shortClusters && asciiLetters(name[1:]) && strings.IndexByte(name[1:], flag.short) >= 0
}

func (c nativeCLI) isLong(name, long string) bool {
	return long != "" && (name == long || c.singleDashLong && name == long[1:])
}

// selects reports whether flags end up setting long (to value, when one is
// required). The last occurrence wins, as in every supported parser.
func (c nativeCLI) selects(flags []string, long, value string) bool {
	found := false
	for i, token := range flags {
		name, attached, hasValue := strings.Cut(token, "=")
		if !c.isLong(name, long) {
			continue
		}
		if value == "" {
			found = true
			continue
		}
		if !hasValue {
			attached = ""
			if i+1 < len(flags) {
				attached = flags[i+1]
			}
		}
		found = attached == value
	}
	return found
}

func asciiLetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] < 'a' || s[i] > 'z') && (s[i] < 'A' || s[i] > 'Z') {
			return false
		}
	}
	return s != ""
}

// nativeIDRule locates a native session id in one machine-output frame. A frame
// is a JSON object whose discriminator key names its type. The id is read from
// the frame itself, or with nested from the object named after the frame type
// ({"event":"result","result":{"conversation_id":...}}). Adjust these rules,
// not the observer, when a CLI moves its id.
type nativeIDRule struct {
	discriminator string
	types         []string // empty accepts every frame type
	nested        bool
	key           string
	provisional   bool
	source        string
	example       string
}

var nativeIDRules = map[Kind][]nativeIDRule{
	KindCursor: {{
		discriminator: "type", types: []string{"system", "user", "assistant", "tool_call", "result"}, key: "session_id",
		source:  "https://cursor.com/docs/cli/reference/output-format: stream-json init, messages, tool calls and terminal all carry session_id",
		example: `{"type":"system","subtype":"init","cwd":"/work","session_id":"7c4d2b1a-0e9f-4a8b-9c7d-6e5f4a3b2c1d"}`,
	}},
	KindClaude: {{
		discriminator: "type", types: []string{"system"}, key: "session_id",
		source:  "system/init frame builder in the Claude Code 2.1.280 binary; system/status in Multidex fixtures",
		example: `{"type":"system","subtype":"init","cwd":"/work","session_id":"9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e13","tools":[]}`,
	}, {
		discriminator: "type", types: []string{"result"}, key: "session_id",
		source:  "live Claude Code 2.1.280 probe: session_id on every frame, equal to --session-id on create and to the id on --resume",
		example: `{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e13"}`,
	}},
	KindCodex: {{
		discriminator: "type", types: []string{"thread.started"}, key: "thread_id",
		source:  "live codex-cli 0.156.0 probe: the first line of `exec` and of `exec resume`, which re-emits the resumed id",
		example: `{"type":"thread.started","thread_id":"0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e"}`,
	}},
	KindAgyCLI: {{
		discriminator: "event", key: "conversation_id",
		source:  "top-level on the init event of a live agy 1.2 stream-json probe",
		example: `{"event":"init","conversation_id":"35f24ff6-0f13-489f-aee8-3ac0f306209b","init":{"cwd":"/work"}}`,
	}, {
		discriminator: "event", nested: true, key: "conversation_id",
		source:  "nested in step_update and result events of a live agy 1.2 stream-json probe",
		example: `{"event":"result","result":{"conversation_id":"35f24ff6-0f13-489f-aee8-3ac0f306209b","status":"SUCCESS"}}`,
	}},
}

// Observed ids are CLI output, so the observer bounds what it keeps. An
// oversized value is truncated, never dropped, so a mismatch still shows; more
// than one distinct id is already ambiguous, so the count cap loses nothing.
const (
	observedIDLimit  = 128
	observedIDsLimit = 8
)

// SessionObserver collects the native session ids a CLI reports in its
// machine output: Codex thread.started.thread_id, Claude/Cursor's session_id and
// Antigravity's conversation_id. It is safe for concurrent use.
type SessionObserver struct {
	rules []nativeIDRule
	mu    sync.Mutex
	ids   []string
}

// NewSessionObserver returns an observer for kind. An unsupported kind yields
// an observer that never reports an id.
func NewSessionObserver(kind Kind) *SessionObserver {
	return &SessionObserver{rules: nativeIDRules[kind]}
}

// Observe reads one output line and returns an id the first time the line
// reports it, so the host can persist a CLI-assigned id before the turn ends.
// Lines that are not JSON frames are ignored.
func (o *SessionObserver) Observe(line []byte) (string, bool) {
	if o == nil || len(o.rules) == 0 {
		return "", false
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' || !o.mentionsKey(line) {
		return "", false
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(line, &frame) != nil {
		return "", false
	}
	first, isNew := "", false
	for _, rule := range o.rules {
		if id := rule.find(frame); id != "" && o.record(id) && !isNew {
			first, isNew = id, true
		}
	}
	return first, isNew
}

// IDs returns the distinct ids observed so far, in first-seen order. A host
// validates an id with ValidateNativeID before it persists or reuses it.
func (o *SessionObserver) IDs() []string {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.ids)
}

func (o *SessionObserver) mentionsKey(line []byte) bool {
	for _, rule := range o.rules {
		if bytes.Contains(line, []byte(`"`+rule.key+`"`)) {
			return true
		}
	}
	return false
}

func (o *SessionObserver) record(id string) bool {
	if len(id) > observedIDLimit {
		id = id[:observedIDLimit]
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.ids) >= observedIDsLimit || slices.ContainsFunc(o.ids, func(seen string) bool { return strings.EqualFold(seen, id) }) {
		return false
	}
	o.ids = append(o.ids, id)
	return true
}

func (r nativeIDRule) find(frame map[string]json.RawMessage) string {
	var frameType string
	if json.Unmarshal(frame[r.discriminator], &frameType) != nil {
		return ""
	}
	if len(r.types) > 0 && !slices.Contains(r.types, frameType) {
		return ""
	}
	object := frame
	if r.nested {
		// A fresh map: Unmarshal would merge into a non-nil one.
		var inner map[string]json.RawMessage
		if frameType == "" || json.Unmarshal(frame[frameType], &inner) != nil {
			return ""
		}
		object = inner
	}
	var id string
	if json.Unmarshal(object[r.key], &id) != nil {
		return ""
	}
	return id
}

// SessionFailure is a classified native-session failure. It wraps
// ErrNativeSessionBusy or ErrNativeSessionUnavailable. Reason is a stable token
// for logs and archives: id_mismatch, ambiguous_id, not_found, load_failed,
// invalid_id, in_use or open_elsewhere. Neither field carries CLI output.
type SessionFailure struct {
	Kind   Kind
	Reason string
	err    error
}

func (f *SessionFailure) Error() string { return f.err.Error() + " (" + f.Reason + ")" }
func (f *SessionFailure) Unwrap() error { return f.err }

// sessionFailureRule maps one CLI diagnostic to a failure class. Unavailable
// rules come first: a fresh session is always correct, while retrying a missing
// one is not. Adjust these rules when a live probe shows the real text.
type sessionFailureRule struct {
	pattern     *regexp.Regexp
	err         error
	reason      string
	provisional bool
	source      string
	example     string
}

var sessionFailureRules = map[Kind][]sessionFailureRule{
	KindCursor: {{
		// The exact print-mode punctuation is not live-verified. Match only
		// this standalone diagnostic, optionally followed by a UUID, never a
		// generic 404, an unreadable project file or a model's quoted text.
		pattern: regexp.MustCompile(`(?im)^\s*(?:error:\s*)?chat not found(?::\s*[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?\s*$`),
		err:     ErrNativeSessionUnavailable, reason: "not_found", provisional: true,
		source:  "https://forum.cursor.com/t/cursor-cli-past-chats-not-showing-up/152450: explicit id returns Chat not found; print-mode formatting remains unverified",
		example: "Error: Chat not found: 7c4d2b1a-0e9f-4a8b-9c7d-6e5f4a3b2c1d",
	}},
	KindClaude: {{
		pattern: regexp.MustCompile(`(?i)no conversation found with session id`),
		err:     ErrNativeSessionUnavailable, reason: "not_found",
		source:  "live Claude Code 2.1.280 probe: --resume of an unknown id exits 1 before any model call",
		example: "No conversation found with session ID: 9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e13",
	}, {
		pattern: regexp.MustCompile(`(?i)failed to resume session|--resume session load failed`),
		err:     ErrNativeSessionUnavailable, reason: "load_failed",
		source:  "Claude Code 2.1.280 binary, --resume of an unreadable transcript",
		example: "--resume session load failed (ENOENT): Unable to load transcript from file",
	}, {
		pattern: regexp.MustCompile(`(?i)invalid session id`),
		err:     ErrNativeSessionUnavailable, reason: "invalid_id",
		source:  "Claude Code 2.1.280 binary, id that is not a UUID",
		example: "Error: Invalid session ID. Must be a valid UUID.",
	}, {
		pattern: regexp.MustCompile(`(?i)session id \S+ is already in use`),
		err:     ErrNativeSessionBusy, reason: "in_use",
		source:  "Claude Code 2.1.280 binary, --session-id of an id that already exists",
		example: "claude: exit status 1: Error: Session ID 9b2f4c1e-7d3a-4f60-8e21-5a9c0b7d4e13 is already in use.",
	}},
	KindCodex: {{
		pattern: regexp.MustCompile(`(?i)no rollout found for (thread|conversation) id`),
		err:     ErrNativeSessionUnavailable, reason: "not_found",
		source:  "live codex-cli 0.156.0 probe: `exec resume` of an unknown id exits 1 with this stderr and empty stdout",
		example: "Error: thread/resume: thread/resume failed: no rollout found for thread id 0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e (code -32600)",
	}, {
		pattern: regexp.MustCompile(`(?i)thread not found`),
		err:     ErrNativeSessionUnavailable, reason: "not_found", provisional: true,
		source:  "codex-cli 0.156.0 binary strings; the text `exec resume` prints is unverified",
		example: "Error: thread not found: 0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e",
	}},
	KindAgyCLI: {{
		// AGY only warns and continues in a new conversation, so a host
		// watching stderr must stop the turn itself.
		pattern: regexp.MustCompile(`(?i)\bconversation "[^"\r\n]*" not found`),
		err:     ErrNativeSessionUnavailable, reason: "not_found",
		source:  "live agy 1.2.10 stream-json probe: --conversation of an unknown id warns, exits 0 and answers from a new conversation",
		example: `warning: conversation "35f24ff6-0f13-489f-aee8-3ac0f306209b" not found`,
	}, {
		pattern: regexp.MustCompile(`(?i)ignoring --conversation`),
		err:     ErrNativeSessionUnavailable, reason: "not_found",
		source:  "agy 1.2.10 binary: Conversation %s not found, ignoring --conversation flag (not printed in stream-json print mode)",
		example: "Conversation 35f24ff6-0f13-489f-aee8-3ac0f306209b not found, ignoring --conversation flag",
	}, {
		pattern: regexp.MustCompile(`(?i)already open in another cli instance`),
		err:     ErrNativeSessionBusy, reason: "open_elsewhere", provisional: true,
		source:  "agy 1.2.10 binary advisory banner (changelog 1.1.10); whether print mode shows it is unverified",
		example: "When you opened this conversation it was already open in another CLI instance on this machine.",
	}},
}

// ClassifySessionFailure decides whether a failed or suspicious native turn
// was a session failure. diagnostic is the process's stderr and/or the error
// text of its terminal frame. observed holds the ids the SessionObserver saw,
// and expected is the id the turn addressed (NewID or ResumeID, empty for a
// CLI-assigned create).
//
// Any observed id other than expected, or more than one distinct id, means the
// CLI answered from a different session: ErrNativeSessionUnavailable, whatever
// the diagnostic says. Otherwise the kind's known diagnostics decide, and nil
// means the failure is unrelated to the session. The result never echoes the
// diagnostic or an id.
func ClassifySessionFailure(kind Kind, diagnostic string, observed []string, expected string) error {
	if !SupportsNativeSessions(kind) {
		return nil
	}
	var distinct []string
	for _, id := range observed {
		if id != "" && !slices.ContainsFunc(distinct, func(seen string) bool { return strings.EqualFold(seen, id) }) {
			distinct = append(distinct, id)
		}
	}
	if expected != "" && slices.ContainsFunc(distinct, func(id string) bool { return !strings.EqualFold(id, expected) }) {
		return &SessionFailure{Kind: kind, Reason: "id_mismatch", err: ErrNativeSessionUnavailable}
	}
	if len(distinct) > 1 {
		return &SessionFailure{Kind: kind, Reason: "ambiguous_id", err: ErrNativeSessionUnavailable}
	}
	for _, rule := range sessionFailureRules[kind] {
		if rule.pattern.MatchString(diagnostic) {
			return &SessionFailure{Kind: kind, Reason: rule.reason, err: rule.err}
		}
	}
	return nil
}

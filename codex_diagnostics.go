// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"regexp"
	"strings"
)

// codexNonFatalDiagnosticPatterns match advisory configuration notices that
// Codex CLI and codex app-server emit through error-shaped wire frames (such
// as top-level `error`, `item.completed` with `type: "error"`, or
// `configWarning`) when `~/.codex/config.toml` contains keys written by another
// Codex surface or version (for example Codex Desktop `computer_use.*` or
// per-project fields) while the session and turn continue normally.
//
// Matching is deliberately narrow so genuine auth, quota, network, sandbox,
// protocol, or session failures are never suppressed.
var codexNonFatalDiagnosticPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?is)\bcodex is ignoring \d+ unrecognized configuration settings?\b`),
	regexp.MustCompile(`(?is)^\s*(?:user|project|system)\s+\([^)\r\n]*config\.toml\):\s+` + "`" + `[^` + "`" + `\r\n]+` + "`" + `\s+is ignored\.?\s*$`),
}

// IsNonFatalDiagnostic reports whether message is a known advisory warning
// that kind may emit inside an error-shaped stream event without failing the
// turn. Hosts use this to avoid showing benign configuration-compatibility
// notices as fatal turn errors or recording them as failure causes.
func IsNonFatalDiagnostic(kind Kind, message string) bool {
	if kind != KindCodex && kind != KindCodexGUI {
		return false
	}
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return false
	}
	for _, pattern := range codexNonFatalDiagnosticPatterns {
		if pattern.MatchString(trimmed) {
			return true
		}
	}
	return false
}

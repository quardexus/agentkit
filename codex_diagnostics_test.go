// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import "testing"

func TestIsNonFatalDiagnosticCodexConfigWarnings(t *testing.T) {
	realWarning := "Codex is ignoring 3 unrecognized configuration settings. Check for typos or deprecated settings.\n" +
		"  user (C:\\Users\\alice\\.codex\\config.toml): `computer_use.windows.always_allowed_app_ids` is ignored.\n" +
		"  user (C:\\Users\\alice\\.codex\\config.toml): `projects.\\\\?\\unc\\192.0.2.10\\share\\project.approval_policy` is ignored.\n" +
		"  user (C:\\Users\\alice\\.codex\\config.toml): `projects.\\\\?\\unc\\192.0.2.10\\share\\project.default_permissions` is ignored."

	positives := []string{
		realWarning,
		"Codex is ignoring 1 unrecognized configuration setting. Check for typos or deprecated settings.",
		"  user (C:\\Users\\alice\\.codex\\config.toml): `computer_use.windows.always_allowed_app_ids` is ignored.",
		"user (/home/user/.codex/config.toml): `projects./work.default_permissions` is ignored.",
	}
	for _, kind := range []Kind{KindCodex, KindCodexGUI} {
		for _, msg := range positives {
			if !IsNonFatalDiagnostic(kind, msg) {
				t.Fatalf("IsNonFatalDiagnostic(%s, %q) = false, want true", kind, msg)
			}
		}
	}

	// Non-Codex kinds must never match Codex rules.
	for _, kind := range []Kind{KindClaude, KindAgyCLI, KindCursor, KindGemini} {
		if IsNonFatalDiagnostic(kind, realWarning) {
			t.Fatalf("IsNonFatalDiagnostic(%s, codex warning) = true, want false", kind)
		}
	}

	// Genuine failures must never be misclassified as non-fatal.
	negatives := []string{
		"",
		"   ",
		"Invalid API key provided.",
		"You exceeded your current quota.",
		"Rate limit reached for model.",
		"Error: thread/resume failed: no rollout found for thread id 0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e",
		"stream disconnected before completion",
		"failed to parse config.toml: expected `=` at line 4",
		"turn failed",
	}
	for _, msg := range negatives {
		if IsNonFatalDiagnostic(KindCodex, msg) || IsNonFatalDiagnostic(KindCodexGUI, msg) {
			t.Fatalf("genuine error %q was misclassified as non-fatal diagnostic", msg)
		}
	}

	// Ensure ClassifySessionFailure never mistakes a config warning for a broken session.
	if err := ClassifySessionFailure(KindCodex, realWarning, []string{"0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e"}, "0199a6c2-5b7e-7c10-9d4f-3e2a1b0c9d8e"); err != nil {
		t.Fatalf("config warning should not classify as session failure: %v", err)
	}
}

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"fmt"
	"slices"
)

// Permissions carries explicit host policy. Zero values inherit native settings.
// Sandbox is Codex's mode or AGY's workspace-write/danger-full-access choice;
// ApprovalPolicy is Codex-only, Mode is Claude-only, SkipPermissions is AGY-only.
// These are transport settings, not interchangeable security guarantees.
type Permissions struct {
	Sandbox         string `json:"sandbox,omitempty"`
	ApprovalPolicy  string `json:"approval_policy,omitempty"`
	Mode            string `json:"permission_mode,omitempty"`
	SkipPermissions bool   `json:"skip_permissions,omitempty"`
}

var ErrInvalidPermissions = errors.New("invalid agent permissions")

// PermissionArgs applies the requested policy on every invocation, including
// resume. In particular, Codex exec resume reloads config defaults; it does not
// reliably preserve the sandbox of the first exec. Config overrides work on
// both forms, whereas --sandbox is rejected by exec resume.
func PermissionArgs(kind Kind, policy Permissions) ([]string, error) {
	if policy == (Permissions{}) {
		return nil, nil
	}
	invalid := func() ([]string, error) {
		return nil, fmt.Errorf("%w: unsupported policy for %s", ErrInvalidPermissions, kind)
	}
	var args []string
	switch kind {
	case KindCodex:
		if policy.Mode != "" || policy.SkipPermissions {
			return invalid()
		}
		if policy.Sandbox != "" {
			if !slices.Contains([]string{"read-only", "workspace-write", "danger-full-access"}, policy.Sandbox) {
				return invalid()
			}
			args = append(args, "--config", `sandbox_mode="`+policy.Sandbox+`"`)
		}
		if policy.ApprovalPolicy != "" {
			if !slices.Contains([]string{"untrusted", "on-request", "on-failure", "never"}, policy.ApprovalPolicy) {
				return invalid()
			}
			args = append(args, "--config", `approval_policy="`+policy.ApprovalPolicy+`"`)
		}
	case KindClaude:
		if policy.Sandbox != "" || policy.ApprovalPolicy != "" || policy.SkipPermissions {
			return invalid()
		}
		if !slices.Contains([]string{"default", "acceptEdits", "bypassPermissions", "plan", "dontAsk", "auto"}, policy.Mode) {
			return invalid()
		}
		args = append(args, "--permission-mode", policy.Mode)
	case KindAgyCLI:
		if policy.Mode != "" || policy.ApprovalPolicy != "" {
			return invalid()
		}
		switch policy.Sandbox {
		case "":
		case "workspace-write":
			args = append(args, "--sandbox=true")
		case "danger-full-access":
			args = append(args, "--sandbox=false")
		default:
			return invalid()
		}
		if policy.SkipPermissions {
			args = append(args, "--dangerously-skip-permissions")
		}
	default:
		return nil, fmt.Errorf("%w: %s has no CLI permissions transport", ErrNotSupported, kind)
	}
	return args, nil
}

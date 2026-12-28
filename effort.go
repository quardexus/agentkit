// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EffortOption is a native reasoning-effort choice. Values are provider/model
// specific: the same name is not a promise of equivalent compute across agents.
type EffortOption struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

var ErrInvalidEffort = errors.New("invalid reasoning effort")

// SupportsEffort reports integrations with an explicit per-session/turn effort
// transport. Discovery-only and CDP integrations must not silently ignore it.
func SupportsEffort(kind Kind) bool {
	return kind == KindClaude || kind == KindCodex || kind == KindCodexGUI || kind == KindAgyCLI
}

// EffortLevels returns the CLI's accepted level names, not a model capability
// guarantee. Codex has an open set of native values; use Model.SupportedEfforts
// from ListModels for its picker. A nil result means no static list is known.
func EffortLevels(kind Kind) []string {
	switch kind {
	case KindClaude:
		// Claude Code 2.1.280 --help; model support is advertised by initialize.
		return []string{"low", "medium", "high", "xhigh", "max"}
	case KindAgyCLI:
		// AGY 1.2.10 --help. Model families can accept a subset of these.
		return []string{"low", "medium", "high", "max"}
	default:
		return nil
	}
}

var effortIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ValidateEffort checks the provider transport, without launching a process.
// Empty means inherit the native default, including on unsupported providers.
// Codex 0.156 advertises an open string, so new native names are not hard-coded
// away. ValidateModelEffort additionally checks a discovered model's choices.
func ValidateEffort(kind Kind, effort string) error {
	if effort == "" {
		return nil
	}
	if !SupportsEffort(kind) {
		return fmt.Errorf("%w: %s has no effort transport", ErrNotSupported, kind)
	}
	if !effortIDPattern.MatchString(effort) {
		return ErrInvalidEffort
	}
	if levels := EffortLevels(kind); len(levels) > 0 && !slices.Contains(levels, effort) {
		return fmt.Errorf("%w: level is not accepted by %s", ErrInvalidEffort, kind)
	}
	return nil
}

// ValidateModelEffort checks known model restrictions as well as the transport.
// Missing native metadata means unknown, not an invented list of capabilities.
func ValidateModelEffort(kind Kind, model Model, effort string) error {
	if err := ValidateEffort(kind, effort); err != nil || effort == "" {
		return err
	}
	if model.SupportsEffort != nil && !*model.SupportsEffort {
		return fmt.Errorf("%w: model does not support reasoning effort", ErrInvalidEffort)
	}
	if len(model.SupportedEfforts) > 0 && !slices.ContainsFunc(model.SupportedEfforts, func(option EffortOption) bool { return option.ID == effort }) {
		return fmt.Errorf("%w: level is not advertised by the model", ErrInvalidEffort)
	}
	return nil
}

// EffortArgs returns argv additions for CLI hosts that do not use TurnArgv.
// It never changes user/project settings or substitutes a different model.
// Codex GUI uses codexapp.TurnOptions.Effort instead of CLI arguments.
func EffortArgs(kind Kind, effort string) ([]string, error) {
	if err := ValidateEffort(kind, effort); err != nil || effort == "" {
		return nil, err
	}
	switch kind {
	case KindCodex:
		return []string{"--config", `model_reasoning_effort="` + effort + `"`}, nil
	case KindClaude, KindAgyCLI:
		return []string{"--effort", effort}, nil
	default:
		return nil, fmt.Errorf("%w: effort must be sent through the provider protocol", ErrNotSupported)
	}
}

func cleanEfforts(options []EffortOption) []EffortOption {
	var result []EffortOption
	seen := make(map[string]bool)
	for _, option := range options {
		if !effortIDPattern.MatchString(option.ID) || seen[option.ID] {
			continue
		}
		seen[option.ID] = true
		option.Description = modelText(option.Description, 1024)
		result = append(result, option)
	}
	return result
}

// Preserve old callers' raw flags when Effort is empty, but reject conflicting
// sources when the caller opts into the typed field.
func hasEffortFlag(kind Kind, flags []string) bool {
	for i, token := range flags {
		if kind != KindCodex {
			if nativeCLIs[kind].sets(token, nativeFlag{long: "--effort"}) {
				return true
			}
			continue
		}
		var assignment string
		switch {
		case token == "-c" || token == "--config":
			if i+1 < len(flags) {
				assignment = flags[i+1]
			}
		case strings.HasPrefix(token, "--config="):
			assignment = strings.TrimPrefix(token, "--config=")
		case strings.HasPrefix(token, "-c"):
			assignment = strings.TrimPrefix(strings.TrimPrefix(token, "-c"), "=")
		}
		key, _, _ := strings.Cut(assignment, "=")
		if strings.Trim(strings.TrimSpace(key), `"'`) == "model_reasoning_effort" {
			return true
		}
	}
	return false
}

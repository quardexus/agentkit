// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DescribeModel discovers the selected model and its effort capabilities without
// starting an agent turn. An empty model selects the CLI's current native default.
// For AGY, the returned ID is the resolved native ID; it is metadata, not a request
// to replace the caller's model selection when launching a turn. Hosts own caching.
//
// AGY 1.1.11+ provides read-only /model and /effort reports. Older or unknown
// versions are rejected before launch because they may interpret slash commands
// as model prompts. Other supported agents use their existing native catalog.
func DescribeModel(ctx context.Context, installation Installation, model string) (Model, error) {
	return (modelLister{command: exec.CommandContext}).describe(ctx, installation, model)
}

func (l modelLister) describe(ctx context.Context, installation Installation, model string) (Model, error) {
	if !installation.Detected || strings.TrimSpace(installation.Path) == "" {
		return Model{}, ErrAgentNotDetected
	}
	if !SupportsModelDiscovery(installation.Kind) || (installation.Surface != SurfaceCLI && !(installation.Kind == KindCodexGUI && installation.Surface == SurfaceGUI)) {
		return Model{}, ErrNotSupported
	}
	if err := ctx.Err(); err != nil {
		return Model{}, err
	}
	if model != "" && !modelIDPattern.MatchString(model) {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	if installation.Kind != KindAgyCLI {
		catalog, err := l.list(ctx, installation)
		if err != nil {
			return Model{}, err
		}
		return selectCatalogModel(catalog, model)
	}
	if !agyReadOnlyModelReports(installation.Version) {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "agentkit-models-*")
	if err != nil {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	defer os.RemoveAll(dir)
	path, prefix, err := modelExecutable(installation)
	if err != nil || len(prefix) != 0 {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	resolved, err := l.agyDescribe(ctx, path, dir, model)
	if ctx.Err() != nil {
		return Model{}, ctx.Err()
	}
	if err != nil {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	return resolved, nil
}

func selectCatalogModel(catalog ModelCatalog, model string) (Model, error) {
	var selected *Model
	for i := range catalog.Models {
		item := &catalog.Models[i]
		if (model != "" && item.ID == model) || (model == "" && item.Default) {
			if selected != nil {
				return Model{}, ErrModelDiscoveryUnavailable
			}
			selected = item
		}
	}
	if selected == nil {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	return *selected, nil
}

var agyReportVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:\+[a-zA-Z0-9.-]+)?$`)

func agyReadOnlyModelReports(version string) bool {
	parts := agyReportVersionPattern.FindStringSubmatch(version)
	if parts == nil {
		return false
	}
	minimum := []int{1, 1, 11}
	var numbers [3]int
	for i := range numbers {
		n, err := strconv.Atoi(parts[i+1])
		if err != nil {
			return false
		}
		numbers[i] = n
	}
	for i, n := range numbers {
		if n != minimum[i] {
			return n > minimum[i]
		}
	}
	return true
}

func (l modelLister) agyDescribe(ctx context.Context, path, dir, model string) (Model, error) {
	var current struct {
		ID     string `json:"id"`
		Label  string `json:"label"`
		Effort string `json:"effort"`
	}
	if err := l.agyModelReport(ctx, path, dir, "model", model, &current); err != nil {
		return Model{}, err
	}
	if !modelIDPattern.MatchString(current.ID) {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	var effort struct {
		Adjustable *bool    `json:"adjustable"`
		Current    string   `json:"current"`
		Available  []string `json:"available"`
	}
	// Pin the second report to the resolved ID, even for an implicit selection,
	// so a native default change between probes cannot mix two models' metadata.
	if err := l.agyModelReport(ctx, path, dir, "effort", current.ID, &effort); err != nil {
		return Model{}, err
	}
	if effort.Adjustable == nil {
		return Model{}, ErrModelDiscoveryUnavailable
	}
	result := Model{ID: current.ID, Name: current.Label, Default: model == "", SupportsEffort: effort.Adjustable}
	if *effort.Adjustable {
		if len(effort.Available) == 0 || !slices.Contains(effort.Available, effort.Current) || (current.Effort != "" && current.Effort != effort.Current) {
			return Model{}, ErrModelDiscoveryUnavailable
		}
		for _, level := range effort.Available {
			if !effortIDPattern.MatchString(level) {
				return Model{}, ErrModelDiscoveryUnavailable
			}
			result.SupportedEfforts = append(result.SupportedEfforts, EffortOption{ID: level})
		}
		result.DefaultEffort = effort.Current
	}
	return cleanModels([]Model{result})[0], nil
}

func (l modelLister) agyModelReport(ctx context.Context, path, dir, report, model string, data any) error {
	args := []string{"--output-format", "json", "--print", "/" + report}
	if model != "" {
		args = append(args, "--model", model)
	}
	command := l.command(ctx, path, args...)
	command.Dir = dir
	command.WaitDelay = time.Second
	configureVersionCommand(command, KindAgyCLI)
	var output modelOutput
	command.Stdout = &output
	command.Stderr = io.Discard
	if err := runCommand(ctx, command, KindAgyCLI); err != nil {
		return err
	}
	var envelope struct {
		Status         string  `json:"status"`
		ConversationID *string `json:"conversation_id"`
		NumTurns       *int    `json:"num_turns"`
		Command        struct {
			Name string          `json:"name"`
			Data json.RawMessage `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(output.Bytes(), &envelope); err != nil {
		return ErrModelDiscoveryUnavailable
	}
	if envelope.Status != "SUCCESS" || envelope.ConversationID == nil || *envelope.ConversationID != "" || envelope.NumTurns == nil || *envelope.NumTurns != 0 || envelope.Command.Name != report {
		return ErrModelDiscoveryUnavailable
	}
	raw := strings.TrimSpace(string(envelope.Command.Data))
	if raw == "" || raw[0] != '{' {
		return ErrModelDiscoveryUnavailable
	}
	return json.Unmarshal(envelope.Command.Data, data)
}

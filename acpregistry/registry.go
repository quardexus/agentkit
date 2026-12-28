// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

// Package acpregistry embeds the official Agent Client Protocol (ACP) Registry
// (https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json), loads
// user-defined ~/.jetbrains/acp.json overrides, and converts them into
// non-network-probing agentkit.Definition entries deduplicated against the
// built-in native CLI IDs.
package acpregistry

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed registry.json
var embeddedRegistryJSON []byte

// RegistryURL is the canonical upstream ACP Registry endpoint.
const RegistryURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

type Registry struct {
	Version string  `json:"version"`
	Agents  []Agent `json:"agents"`
}

type Agent struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Description  string       `json:"description,omitempty"`
	Repository   string       `json:"repository,omitempty"`
	Website      string       `json:"website,omitempty"`
	Icon         string       `json:"icon,omitempty"`
	Distribution Distribution `json:"distribution"`
}

type Distribution struct {
	Binary map[string]BinaryTarget `json:"binary,omitempty"`
	Npx    *PackageTarget          `json:"npx,omitempty"`
	Uvx    *PackageTarget          `json:"uvx,omitempty"`
}

type BinaryTarget struct {
	Archive string            `json:"archive"`
	Cmd     string            `json:"cmd"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type PackageTarget struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Embedded parses and returns the embedded ACP Registry snapshot.
func Embedded() (Registry, error) {
	return Parse(embeddedRegistryJSON)
}

// Parse decodes an ACP Registry JSON document.
func Parse(raw []byte) (Registry, error) {
	var reg Registry
	if err := json.Unmarshal(raw, &reg); err != nil {
		return Registry{}, fmt.Errorf("parse acp registry: %w", err)
	}
	return reg, nil
}

// RawEmbeddedJSON returns a copy of the embedded registry bytes.
func RawEmbeddedJSON() []byte {
	return append([]byte(nil), embeddedRegistryJSON...)
}

// PlatformKey returns the ACP Registry binary distribution key for GOOS/GOARCH.
func PlatformKey(goos, goarch string) string {
	arch := goarch
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	return goos + "-" + arch
}

// CurrentPlatformKey returns the ACP Registry key for the running host.
func CurrentPlatformKey() string {
	return PlatformKey(runtime.GOOS, runtime.GOARCH)
}

// BinaryBasename extracts the executable basename from a registry target cmd.
func BinaryBasename(cmd string) string {
	cleaned := strings.TrimSpace(strings.TrimPrefix(cmd, "./"))
	cleaned = strings.TrimPrefix(cleaned, ".\\")
	if cleaned == "" {
		return ""
	}
	return filepath.Base(cleaned)
}

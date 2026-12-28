// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestEffortTransportForEveryCatalogEntry(t *testing.T) {
	for _, definition := range DefaultCatalog().All() {
		kind := definition.Kind
		if definition.Capabilities.CanSetEffort != SupportsEffort(kind) {
			t.Fatalf("%s catalog does not describe its effort transport", definition.ID)
		}
		if args, err := EffortArgs(kind, ""); err != nil || len(args) != 0 {
			t.Fatalf("%s default changed: %v %v", kind, args, err)
		}
		if !SupportsEffort(kind) {
			if _, err := EffortArgs(kind, "high"); !errors.Is(err, ErrNotSupported) {
				t.Fatalf("%s must not silently drop effort: %v", kind, err)
			}
		}
	}
}

func TestEffortArgsAndValidation(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindAgyCLI, KindCodex} {
		args, err := EffortArgs(kind, "high")
		want := []string{"--effort", "high"}
		if kind == KindCodex {
			want = []string{"--config", `model_reasoning_effort="high"`}
		}
		if err != nil || !reflect.DeepEqual(args, want) {
			t.Fatalf("%s: %v %v", kind, args, err)
		}
		for _, invalid := range []string{"--help", "high\n", `high"`, "high low", "High", "high\x00"} {
			if _, err := EffortArgs(kind, invalid); !errors.Is(err, ErrInvalidEffort) {
				t.Fatalf("%s accepted invalid effort %q: %v", kind, invalid, err)
			}
		}
	}
	if err := ValidateEffort(KindCodex, "future-native-level"); err != nil {
		t.Fatal("Codex's open native effort set must remain forward compatible", err)
	}
	for _, tc := range []struct {
		kind   Kind
		effort string
	}{{KindClaude, "ultra"}, {KindAgyCLI, "xhigh"}} {
		if err := ValidateEffort(tc.kind, tc.effort); !errors.Is(err, ErrInvalidEffort) {
			t.Fatal("accepted another provider's level", tc, err)
		}
	}
	if _, err := EffortArgs(KindCodexGUI, "high"); !errors.Is(err, ErrNotSupported) {
		t.Fatal("app-server must use its protocol, not CLI flags", err)
	}
}

func TestNativeTurnsCarryEffortOnCreateAndResume(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAgyCLI} {
		for _, resume := range []bool{false, true} {
			opts := TurnArgvOptions{Kind: kind, Model: "native-model", Effort: "high"}
			switch kind {
			case KindClaude:
				opts.NewID = testClaudeID
			case KindCodex:
				opts.Flags = testCodexManaged
			case KindAgyCLI:
				opts.Flags = testAgyManaged
			}
			if resume {
				opts.NewID, opts.ResumeID = "", testOtherID
			}
			argv, err := TurnArgv(opts)
			if err != nil {
				t.Fatal(err)
			}
			effort, _ := EffortArgs(kind, "high")
			index := slices.Index(argv, effort[len(effort)-1])
			if index < 1 || argv[index-1] != effort[0] {
				t.Fatalf("effort lost: %v", argv)
			}
			if resume && !slices.Contains(argv, testOtherID) {
				t.Fatalf("resume lost: %v", argv)
			}
		}
	}
}

func TestNativeTurnsRejectConflictingEffortButPreserveLegacyFlags(t *testing.T) {
	for _, tc := range []struct {
		kind  Kind
		flags []string
	}{
		{KindClaude, []string{"--effort", "low"}}, {KindClaude, []string{"--effort=low"}},
		{KindAgyCLI, []string{"--effort", "low"}}, {KindAgyCLI, []string{"-effort=low"}},
		{KindCodex, []string{"-c", `model_reasoning_effort="low"`}},
		{KindCodex, []string{"--config=model_reasoning_effort=low"}},
		{KindCodex, []string{"-cmodel_reasoning_effort=low"}},
		{KindCodex, []string{"-c=model_reasoning_effort=low"}},
		{KindCodex, []string{"--config", ` "model_reasoning_effort" = "low"`}},
	} {
		opts := TurnArgvOptions{Kind: tc.kind, Effort: "high", ResumeID: testOtherID, Flags: slices.Clone(tc.flags)}
		if tc.kind == KindCodex {
			opts.Flags = append(opts.Flags, "--json")
		}
		if tc.kind == KindAgyCLI {
			opts.Flags = append(opts.Flags, "--output-format", "stream-json")
		}
		if _, err := TurnArgv(opts); !errors.Is(err, ErrInvalidNativeTurn) {
			t.Fatalf("conflict accepted: %v %v", tc, err)
		}
		opts.Effort = ""
		if _, err := TurnArgv(opts); err != nil {
			t.Fatalf("legacy flags broken: %v %v", tc, err)
		}
	}
}

func TestValidateModelEffortUsesNativeMetadata(t *testing.T) {
	yes, no := true, false
	model := Model{SupportsEffort: &yes, SupportedEfforts: []EffortOption{{ID: "medium"}, {ID: "high"}}}
	if err := ValidateModelEffort(KindCodex, model, "high"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateModelEffort(KindCodex, model, "max"); !errors.Is(err, ErrInvalidEffort) {
		t.Fatal(err)
	}
	model.SupportsEffort = &no
	if err := ValidateModelEffort(KindClaude, model, "high"); !errors.Is(err, ErrInvalidEffort) {
		t.Fatal(err)
	}
	if err := ValidateModelEffort(KindClaude, Model{}, "high"); err != nil {
		t.Fatal("unknown metadata is not false", err)
	}
	if err := ValidateModelEffort(KindClaude, model, ""); err != nil {
		t.Fatal("empty must inherit", err)
	}
}

func TestModelEffortMetadataIsSanitizedWithoutInventingDefaults(t *testing.T) {
	no := false
	models := cleanModels([]Model{
		{ID: "one", DefaultEffort: "high", SupportedEfforts: []EffortOption{{ID: "high", Description: " safe\ntext "}, {ID: "high"}, {ID: "--bad"}, {ID: "bad\x00"}}},
		{ID: "two", DefaultEffort: "max", SupportedEfforts: []EffortOption{{ID: "low"}}},
		{ID: "three", SupportsEffort: &no, DefaultEffort: "high", SupportedEfforts: []EffortOption{{ID: "high"}}},
		{ID: "unknown"},
	})
	if !reflect.DeepEqual(models[0].SupportedEfforts, []EffortOption{{ID: "high", Description: "safetext"}}) || models[0].DefaultEffort != "high" {
		t.Fatalf("bad sanitized metadata: %#v", models[0])
	}
	if models[1].DefaultEffort != "" || models[2].DefaultEffort != "" || len(models[2].SupportedEfforts) != 0 || models[3].SupportsEffort != nil {
		t.Fatalf("invented effort metadata: %#v", models)
	}
}

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestExplicitPermissionsSurviveCodexResume(t *testing.T) {
	policy := Permissions{Sandbox: "danger-full-access", ApprovalPolicy: "never"}
	for _, id := range []string{"", testCodexID} {
		args, err := TurnArgv(TurnArgvOptions{Kind: KindCodex, ResumeID: id, Flags: []string{"--json"}, Permissions: policy})
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{`sandbox_mode="danger-full-access"`, `approval_policy="never"`} {
			if !slices.Contains(args, value) {
				t.Fatalf("policy lost on resume %q: %v", id, args)
			}
		}
		if slices.Contains(args, "--sandbox") {
			t.Fatal("resume-incompatible flag", args)
		}
	}
}

func TestPermissionTransportsAreExplicitAndProviderSpecific(t *testing.T) {
	for _, tc := range []struct {
		kind   Kind
		policy Permissions
		want   []string
	}{
		{KindClaude, Permissions{Mode: "acceptEdits"}, []string{"--permission-mode", "acceptEdits"}},
		{KindAgyCLI, Permissions{Sandbox: "workspace-write", SkipPermissions: true}, []string{"--sandbox=true", "--dangerously-skip-permissions"}},
		{KindAgyCLI, Permissions{Sandbox: "danger-full-access"}, []string{"--sandbox=false"}},
	} {
		got, err := PermissionArgs(tc.kind, tc.policy)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: %v %v", tc.kind, got, err)
		}
	}
	for _, def := range DefaultCatalog().All() {
		if args, err := PermissionArgs(def.Kind, Permissions{}); err != nil || len(args) != 0 {
			t.Fatal("inherit changed", def.Kind, args, err)
		}
	}
	for _, tc := range []struct {
		kind   Kind
		policy Permissions
	}{
		{KindClaude, Permissions{Sandbox: "danger-full-access"}},
		{KindCodex, Permissions{Mode: "bypassPermissions"}},
		{KindCodex, Permissions{Sandbox: "workspace-write\n"}},
		{KindAgyCLI, Permissions{Sandbox: "read-only"}},
	} {
		if _, err := PermissionArgs(tc.kind, tc.policy); !errors.Is(err, ErrInvalidPermissions) {
			t.Fatalf("unsafe policy accepted: %v %v", tc, err)
		}
	}
}

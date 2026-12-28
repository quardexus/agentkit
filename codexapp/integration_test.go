// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestInstalledCodexAppServerHandshake(t *testing.T) {
	if os.Getenv("CODEX_APP_SERVER_INTEGRATION") != "1" {
		t.Skip("set CODEX_APP_SERVER_INTEGRATION=1 to probe the installed Codex")
	}
	path, err := exec.LookPath("codex")
	if err != nil {
		t.Skipf("codex is not installed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := Start(ctx, path, ClientInfo{Name: "quardexus_test", Title: "Quardexus integration test", Version: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

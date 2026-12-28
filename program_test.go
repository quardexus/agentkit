// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const npmLauncher = "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n\r\n" +
	"IF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n  SET PATHEXT=%PATHEXT:;.JS;=;%\r\n)\r\n\r\n" +
	"endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\" FLAGS \"%dp0%\\node_modules\\@vendor\\agent\\TARGET\" %*\r\n"

func putFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// cmd.exe would run "model&calc" as two commands, so launchers are only read.
func TestBatchLauncherIsResolvedToItsProgram(t *testing.T) {
	dir := t.TempDir()
	node := putFile(t, filepath.Join(dir, "node.exe"), "")
	script := putFile(t, filepath.Join(dir, "node_modules", "@vendor", "agent", "cli.js"), "")
	native := putFile(t, filepath.Join(dir, "node_modules", "@vendor", "agent", "bin", "agent.exe"), "")
	launcher := func(name, content string) string { return putFile(t, filepath.Join(dir, name), content) }
	npm := func(flags, target string) string {
		return strings.NewReplacer("FLAGS", flags, "TARGET", target).Replace(npmLauncher)
	}
	launcher("inner.cmd", npm("", "cli.js"))
	for name, tc := range map[string]struct {
		content string
		program string
		args    []string
	}{
		"npm":            {npm("", "cli.js"), node, []string{script}},
		"npm with flags": {npm("--no-warnings --max-old-space-size=4096", "cli.js"), node, []string{"--no-warnings", "--max-old-space-size=4096", script}},
		"npm binary":     {"@ECHO off\r\nCALL :find_dp0\r\n\"%dp0%\\node_modules\\@vendor\\agent\\bin\\agent.exe\"   %*\r\n", native, nil},
		"pnpm":           {"@SETLOCAL\r\n@IF EXIST \"%~dp0\\node.exe\" (\r\n  \"%~dp0\\node.exe\"  \"%~dp0\\node_modules\\@vendor\\agent\\cli.js\" %*\r\n) ELSE (\r\n  node  \"%~dp0\\node_modules\\@vendor\\agent\\cli.js\" %*\r\n)\r\n", node, []string{script}},
		"yarn":           {"@\"%~dp0\\inner.cmd\"   %*\r\n", node, []string{script}},
	} {
		program, args, err := batchProgram(launcher("agent.cmd", tc.content), 0)
		if err != nil || program != tc.program || !reflect.DeepEqual(args, tc.args) {
			t.Errorf("%s: %q %q %v", name, program, args, err)
		}
	}
	for name, content := range map[string]string{
		"another script": "@echo off\r\npython \"%~dp0\\agent.py\" %*\r\n",
		"plain command":  "@claude %*\r\n",
		"missing target": npm("", "gone.js"),
		"itself":         "@\"%~dp0\\agent.cmd\" %*\r\n",
		"empty":          "",
	} {
		if program, args, err := batchProgram(launcher("agent.cmd", content), 0); !errors.Is(err, ErrBatchLauncher) {
			t.Errorf("%s: %q %q %v", name, program, args, err)
		}
	}
}

func TestProgramOfAnInstallation(t *testing.T) {
	dir := t.TempDir()
	executable := putFile(t, filepath.Join(dir, "agent.exe"), "")
	if program, args, err := (Installation{Path: executable}).Program(); err != nil || program != executable || args != nil {
		t.Fatalf("%q %q %v", program, args, err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	codex := Installation{Kind: KindCodex, Path: putFile(t, filepath.Join(dir, "codex.cmd"), "")}
	if program, args, err := codex.Program("exec", "--model", "gpt-6[1m]"); err != nil || program != codex.Path || len(args) != 3 {
		t.Fatalf("%q %q %v", program, args, err)
	}
	for _, argument := range []string{"a&b", "a|b", "a>b", "a<b", "a^b", "%PATH%", "!x!", `"`, "a\nb", "(a)", "a;b"} {
		if _, _, err := codex.Program("--model", argument); !errors.Is(err, ErrBatchLauncher) {
			t.Fatalf("%q: %v", argument, err)
		}
	}
	arch, triple := "x64", "x86_64-pc-windows-msvc"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64-pc-windows-msvc"
	}
	native := putFile(t, filepath.Join(dir, "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-"+arch, "vendor", triple, "bin", "codex.exe"), "")
	if program, args, err := codex.Program("a&b"); err != nil || program != native || !reflect.DeepEqual(args, []string{"a&b"}) {
		t.Fatalf("%q %q %v", program, args, err)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	// The arguments of a real launcher reach the script as they are.
	putFile(t, filepath.Join(dir, "node_modules", "@vendor", "agent", "cli.js"), "process.stdout.write(process.argv.slice(2).join('|'))")
	launcher := putFile(t, filepath.Join(dir, "agent.cmd"), strings.NewReplacer("FLAGS", "", "TARGET", "cli.js").Replace(npmLauncher))
	program, args, err := Installation{Path: launcher}.Program("--model", "x&echo injected&rem", "%PATH%", "two\nlines \"quoted\"")
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(program, args...).Output()
	if err != nil || string(output) != "--model|x&echo injected&rem|%PATH%|two\nlines \"quoted\"" {
		t.Fatalf("%q %v", output, err)
	}
}

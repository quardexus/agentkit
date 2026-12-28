// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// ErrBatchLauncher reports a .cmd or .bat file that names no known program,
// where cmd.exe would read the arguments as commands.
var ErrBatchLauncher = errors.New("the agent is installed as a batch file, which cannot take these arguments safely")

// Program returns what to start to give these arguments to the agent. Package
// managers for Windows install agents as .cmd files, and cmd.exe executes parts
// of the arguments of such a file. It is therefore read for the program it
// names; a file that names none is started only with arguments of plain letters.
func (i Installation) Program(args ...string) (path string, argv []string, err error) {
	if runtime.GOOS != "windows" || !isBatchFile(i.Path) {
		return i.Path, args, nil
	}
	if i.Kind == KindCodex || i.Kind == KindCodexGUI {
		if native := nativeCodex(i.Path); native != "" {
			return native, args, nil
		}
	}
	path, prefix, err := batchProgram(i.Path, 0)
	if errors.Is(err, ErrBatchLauncher) && !slices.ContainsFunc(args, func(arg string) bool { return !plainArgument.MatchString(arg) }) {
		return i.Path, args, nil
	}
	return path, append(prefix, args...), err
}

var plainArgument = regexp.MustCompile(`^[\w .:/\\@=,+~\[\]-]*$`)

func isBatchFile(path string) bool {
	extension := strings.ToLower(filepath.Ext(path))
	return extension == ".cmd" || extension == ".bat"
}

// batchCall is the line of a generated launcher that passes the arguments on:
// "%_prog%" --flag "%dp0%\node_modules\package\cli.js" %*
var batchCall = regexp.MustCompile(`(?i)(?:"%_prog%"|"%(?:~dp0|dp0%)\\?node\.exe"|\bnode(?:\.exe)?)?((?:\s+--?[\w=.,:/@-]+)*)\s*"%(?:~dp0|dp0%)\\?([^"%]+)"\s+%\*`)

func batchProgram(path string, depth int) (string, []string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, 64<<10))
	if err != nil {
		return "", nil, err
	}
	calls := batchCall.FindAllStringSubmatch(string(text), -1)
	if len(calls) == 0 || depth > 4 {
		return "", nil, fmt.Errorf("%w: %s", ErrBatchLauncher, path)
	}
	call := calls[len(calls)-1] // an ELSE branch repeats the call for a node on PATH
	target := filepath.Join(filepath.Dir(path), filepath.FromSlash(strings.ReplaceAll(call[2], `\`, "/")))
	if info, err := os.Stat(target); err != nil || info.IsDir() {
		return "", nil, fmt.Errorf("%w: %s starts %s, which is not there", ErrBatchLauncher, path, target)
	}
	switch extension := strings.ToLower(filepath.Ext(target)); {
	case extension == ".exe":
		return target, nil, nil
	case isBatchFile(target):
		return batchProgram(target, depth+1)
	case extension == "" || extension == ".js" || extension == ".cjs" || extension == ".mjs":
		node := filepath.Join(filepath.Dir(path), "node.exe")
		if info, err := os.Stat(node); err != nil || info.IsDir() {
			if node, err = exec.LookPath("node"); err != nil {
				return "", nil, err
			}
			if isBatchFile(node) {
				return "", nil, fmt.Errorf("%w: %s", ErrBatchLauncher, node)
			}
		}
		return node, append(strings.Fields(call[1]), target), nil
	}
	return "", nil, fmt.Errorf("%w: %s", ErrBatchLauncher, path)
}

// nativeCodex finds the binary inside the npm package of Codex. Its JavaScript
// launcher would leave that binary running when only the launcher is stopped.
func nativeCodex(path string) string {
	arch, triple := "x64", "x86_64-pc-windows-msvc"
	if runtime.GOARCH == "arm64" {
		arch, triple = "arm64", "aarch64-pc-windows-msvc"
	}
	root := filepath.Join(filepath.Dir(path), "node_modules", "@openai", "codex")
	for _, vendor := range []string{
		filepath.Join(root, "node_modules", "@openai", "codex-win32-"+arch, "vendor", triple),
		filepath.Join(filepath.Dir(root), "codex-win32-"+arch, "vendor", triple),
		filepath.Join(root, "vendor", triple),
	} {
		for _, folder := range []string{"bin", "codex"} {
			candidate := filepath.Join(vendor, folder, "codex.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return ""
}

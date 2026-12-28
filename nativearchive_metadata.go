// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Claude commonly starts with file-history-snapshot rather than a message.
// Inspect bounded head/tail windows, never decode its project directory name
// or mistake a message's text for workspace/title metadata.
func readClaudeCatalogMetadata(ctx context.Context, file *os.File, candidate *archiveCandidate) error {
	info, err := file.Stat()
	if err != nil {
		return ErrNativeArchiveIO
	}
	const window = int64(64 << 10)
	starts := []int64{0}
	if info.Size() > window {
		starts = append(starts, max(window, info.Size()-window))
	}
	d := &candidate.descriptor
	for _, start := range starts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		size := min(window, info.Size()-start)
		raw := make([]byte, int(size))
		if _, err := file.ReadAt(raw, start); err != nil && err != io.EOF {
			return ErrNativeArchiveIO
		}
		if start > 0 {
			if nl := bytes.IndexByte(raw, '\n'); nl >= 0 {
				raw = raw[nl+1:]
			} else {
				continue
			}
		}
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			frame := archiveObject(line)
			if frame == nil {
				continue
			}
			if id := archiveString(frame, "sessionId"); id != "" && id != d.Ref.ID {
				d.Capabilities.ResumeExact = false
				continue
			}
			if d.Cwd == "" {
				d.Cwd = archiveString(frame, "cwd")
			}
			if d.CreatedAt.IsZero() {
				_ = json.Unmarshal(frame["timestamp"], &d.CreatedAt)
			}
			if d.Model == "" {
				d.Model = archiveString(archiveObject(frame["message"]), "model")
			}
			if title := archiveString(frame, "customTitle"); title != "" {
				d.Title = archiveTitle(title)
			} else if d.Title == "" && archiveString(frame, "type") == "summary" {
				d.Title = archiveTitle(archiveString(frame, "summary"))
			}
		}
	}
	return nil
}

func nativeArchiveFileURI(value string) string {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "file" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsRune(u.Path, 0) {
		return ""
	}
	path := u.Path
	if u.Host != "" && u.Host != "localhost" {
		if runtime.GOOS != "windows" || strings.ContainsAny(u.Host, ":/\\") {
			return ""
		}
		path = "//" + u.Host + path
	} else if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

func archiveString(object map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(object[key], &value)
	return value
}

func archiveObject(raw json.RawMessage) map[string]json.RawMessage {
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	return object
}

func archiveTitle(value string) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > 256 {
		return string(runes[:256])
	}
	return value
}

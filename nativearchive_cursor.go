// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func defaultCursorArchiveRoot(ide bool) (string, error) {
	var root string
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ErrInvalidNativeArchive
	}
	if ide {
		switch runtime.GOOS {
		case "windows":
			root = filepath.Join(os.Getenv("APPDATA"), "Cursor", "User", "globalStorage")
		case "darwin":
			root = filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage")
		default:
			config := os.Getenv("XDG_CONFIG_HOME")
			if config == "" {
				config = filepath.Join(home, ".config")
			}
			root = filepath.Join(config, "Cursor", "User", "globalStorage")
		}
	} else {
		root = os.Getenv("CURSOR_CONFIG_DIR")
		if root == "" {
			if config := os.Getenv("XDG_CONFIG_HOME"); config != "" {
				root = filepath.Join(config, "cursor")
			} else {
				root = filepath.Join(home, ".cursor")
			}
		}
	}
	return root, nil
}

// Cursor CLI exposes identities in directory names, but the main/child
// relationship and original workspace exist only in its SQLite store. Do not
// infer either from the workspace hash or promise resumability from a filename.
// Existing host-owned bindings resume by ID without consulting this catalog.
func (a *fileNativeArchive) addCursorNativeSources(ctx context.Context, candidates map[string]*archiveCandidate) error {
	if a.options.Format == "cursor-gui" || a.options.Format == "cursor-ide" {
		return ErrNotSupported
	}
	root := filepath.Join(a.options.Root, "chats")
	return archiveWalk(ctx, root, func(path string, entry fs.DirEntry) error {
		if entry.IsDir() || entry.Name() != "store.db" {
			return nil
		}
		id := filepath.Base(filepath.Dir(path))
		if !canonicalUUID(id) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || len(strings.Split(filepath.ToSlash(rel), "/")) != 3 {
			return nil
		}
		if err := archivePathWithin(a.options.Root, path); err != nil {
			return ErrNativeArchiveIO
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return ErrNativeArchiveIO
		}
		ref := NativeSessionRef{Kind: KindCursor, ProfileID: a.options.ProfileID, ID: id}
		key := archiveRefKey(ref)
		if candidates[key] != nil {
			return ErrNativeArchiveIO
		}
		candidates[key] = &archiveCandidate{descriptor: NativeSessionDescriptor{
			Ref:          ref,
			UpdatedAt:    info.ModTime().UTC(),
			Capabilities: NativeSessionCapabilities{ListSessions: true},
		}}
		return nil
	})
}

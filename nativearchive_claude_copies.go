// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
)

// Claude Code keeps one project folder per working-directory spelling. Desktop
// builds have named that folder after the resolved path (a mapped drive's UNC
// share, a packaged app's redirected AppData) while the CLI names it after the
// path as given, and a resume under another spelling copies the whole
// conversation. `claude --resume <id>` reads only the folder of its own working
// directory: a copy elsewhere is invisible to it, and an older copy in that
// folder would silently drop newer turns. A duplicated ID is therefore
// resumable through the copy in its own workspace folder, and only once that
// copy is shown to contain the last entry of every other copy.

var errClaudeCopiesDiverge = fmt.Errorf("%w: the copy Claude resumes from the session workspace is missing or lacks newer turns from another copy", ErrNativeSessionAmbiguous)

// claudeTranscriptCopy is one stored transcript of a Claude session ID.
type claudeTranscriptCopy struct {
	path       string
	folder     string
	size       int64
	descriptor NativeSessionDescriptor
	// Cached last entry: lastDone once scanned, lastKnown unless the scan limit
	// stopped before any entry with a uuid was found.
	last      string
	lastKnown bool
	lastDone  bool
}

// claudeProjectFolder mirrors the folder name Claude Code derives from a
// working directory: each UTF-16 code unit outside [A-Za-z0-9] becomes '-'.
func claudeProjectFolder(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// Windows folder names are case-insensitive, so D:\x and d:\x share a folder.
func sameClaudeProjectFolder(folder, want string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(folder, want)
	}
	return folder == want
}

// claudeHomeCopies returns the copies stored in the folder of their own
// working directory, largest first. A copy whose records name another session
// is never eligible to be resumed.
func claudeHomeCopies(c *archiveCandidate) []int {
	var home []int
	for i, item := range c.copies {
		d := item.descriptor
		if d.Cwd == "" || d.Ref.SubagentID == "" && !d.Capabilities.ResumeExact {
			continue
		}
		if sameClaudeProjectFolder(item.folder, claudeProjectFolder(d.Cwd)) {
			home = append(home, i)
		}
	}
	sort.SliceStable(home, func(x, y int) bool { return c.copies[home[x]].size > c.copies[home[y]].size })
	return home
}

func claudeNewestCopy(c *archiveCandidate) NativeSessionDescriptor {
	newest := c.copies[0].descriptor
	for _, item := range c.copies[1:] {
		if item.descriptor.UpdatedAt.After(newest.UpdatedAt) {
			newest = item.descriptor
		}
	}
	return newest
}

// preferClaudeHomeCopy is the catalog's cheap estimate: the home copy is used
// when it is at least as large as every other copy. It reads no transcript;
// DescribeSession verifies before a caller may resume.
func preferClaudeHomeCopy(c *archiveCandidate) {
	c.ambiguous = true
	c.descriptor = claudeNewestCopy(c)
	home := claudeHomeCopies(c)
	if len(home) == 0 {
		return
	}
	for _, item := range c.copies {
		if item.size > c.copies[home[0]].size {
			return
		}
	}
	c.ambiguous = false
	c.descriptor = c.copies[home[0]].descriptor
	c.path = c.copies[home[0]].path
}

// verifyClaudeHomeCopy selects the home copy that contains the last entry of
// every other copy. Without one the candidate stays ambiguous.
func verifyClaudeHomeCopy(ctx context.Context, c *archiveCandidate) error {
	c.ambiguous = true
	c.descriptor = claudeNewestCopy(c)
	for _, h := range claudeHomeCopies(c) {
		want := make([]string, 0, len(c.copies)-1)
		provable := true
		for j := range c.copies {
			if j == h {
				continue
			}
			item := &c.copies[j]
			if !item.lastDone {
				id, known, err := claudeLastEntryID(ctx, item.path)
				if err != nil {
					return err
				}
				item.last, item.lastKnown, item.lastDone = id, known, true
			}
			if !item.lastKnown {
				provable = false
				break
			}
			if item.last != "" {
				want = append(want, item.last)
			}
		}
		if !provable {
			continue
		}
		ok, err := claudeContainsEntries(ctx, c.copies[h].path, want)
		if err != nil {
			return err
		}
		if ok {
			c.ambiguous = false
			c.descriptor = c.copies[h].descriptor
			c.path = c.copies[h].path
			return nil
		}
	}
	return nil
}

// claudeLastEntryID returns the uuid of the last transcript entry that has
// one; title, mode and queue records carry none and are skipped. It walks back
// in bounded windows. known is false when the scan limit stopped it first.
func claudeLastEntryID(ctx context.Context, path string) (id string, known bool, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", false, ErrNativeArchiveIO
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, ErrNativeArchiveIO
	}
	const window = int64(256 << 10)
	const limit = int64(64 << 20)
	end := info.Size()
	// rest is the end of a line whose beginning lies in an earlier window.
	var rest []byte
	for scanned := int64(0); end > 0; {
		if scanned >= limit {
			return "", false, nil
		}
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		start := max(0, end-window)
		chunk := make([]byte, end-start, end-start+int64(len(rest)))
		if _, err := file.ReadAt(chunk, start); err != nil && err != io.EOF {
			return "", false, ErrNativeArchiveIO
		}
		lines := bytes.Split(append(chunk, rest...), []byte{'\n'})
		first := 0
		if start > 0 {
			rest, first = lines[0], 1
		}
		for i := len(lines) - 1; i >= first; i-- {
			if id := archiveString(archiveObject(lines[i]), "uuid"); canonicalUUID(id) {
				return id, true, nil
			}
		}
		scanned += end - start
		end = start
	}
	return "", true, nil
}

// claudeContainsEntries reports whether every id occurs as a transcript entry
// uuid in path. One streaming pass keeps an overlap so no read boundary splits
// a match.
func claudeContainsEntries(ctx context.Context, path string, ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	needles := make([][]byte, len(ids))
	longest := 0
	for i, id := range ids {
		needles[i] = []byte(`"uuid":"` + id + `"`)
		longest = max(longest, len(needles[i]))
	}
	file, err := os.Open(path)
	if err != nil {
		return false, ErrNativeArchiveIO
	}
	defer file.Close()
	found := make([]bool, len(needles))
	remaining := len(needles)
	chunk := make([]byte, 1<<20)
	buf := make([]byte, 0, len(chunk)+longest)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, readErr := file.Read(chunk)
		buf = append(buf, chunk[:n]...)
		for i, needle := range needles {
			if !found[i] && bytes.Contains(buf, needle) {
				found[i] = true
				remaining--
			}
		}
		if remaining == 0 {
			return true, nil
		}
		if readErr == io.EOF {
			return false, nil
		}
		if readErr != nil {
			return false, ErrNativeArchiveIO
		}
		if keep := longest - 1; len(buf) > keep {
			buf = append(buf[:0], buf[len(buf)-keep:]...)
		}
	}
}

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"encoding/json"
	"fmt"
	"strconv"
)

func archiveBool(object map[string]json.RawMessage, key string) bool {
	var value bool
	_ = json.Unmarshal(object[key], &value)
	return value
}

// normalizeArchiveItem maps one Claude or Codex transcript record to the
// history DTO. Records it does not understand keep their raw JSON in an
// unknown block, so nothing retained is hidden from a reader.
func normalizeArchiveItem(kind Kind, raw []byte, ordinal int64) (NativeHistoryItem, bool, []string) {
	item := NativeHistoryItem{ID: fmt.Sprintf("record:%d", ordinal), Ordinal: ordinal, Role: "metadata", NativeType: "unknown", Blocks: []NativeContentBlock{}}
	var frame map[string]json.RawMessage
	if json.Unmarshal(raw, &frame) != nil || frame == nil {
		item.NativeType = "malformed"
		item.Blocks = append(item.Blocks, NativeContentBlock{Type: "unknown"})
		return item, false, []string{"malformed_record"}
	}
	item.NativeType = archiveString(frame, "type")
	if item.NativeType == "" {
		item.NativeType = "unknown"
	}
	item.Timestamp = archiveString(frame, "timestamp")
	meta := false
	switch kind {
	case KindClaude:
		if id := archiveString(frame, "uuid"); id != "" {
			item.ID = id
		}
		item.ParentID = archiveString(frame, "parentUuid")
		item.LogicalParentID = archiveString(frame, "logicalParentUuid")
		item.Sidechain = archiveBool(frame, "isSidechain") || archiveString(frame, "teamName") != ""
		meta = archiveBool(frame, "isMeta")
		switch item.NativeType {
		case "user", "assistant":
			item.Role = item.NativeType
			message := archiveObject(frame["message"])
			item.Blocks = archiveContentBlocks(message["content"], []string{"message", "content"})
		case "system":
			item.Role = "system"
			if archiveString(frame, "subtype") == "compact_boundary" {
				item.Blocks = append(item.Blocks, NativeContentBlock{Type: "compaction", Raw: frame["compactMetadata"]})
			}
			if text := archiveString(frame, "content"); text != "" {
				item.Blocks = append(item.Blocks, NativeContentBlock{Type: "text", Text: text, textPath: []string{"content"}})
			}
		case "attachment":
			attachment := archiveObject(frame["attachment"])
			item.Blocks = append(item.Blocks, NativeContentBlock{Type: "file", Name: archiveString(attachment, "filename"), Raw: frame["attachment"]})
		}
	case KindCodex:
		payload := archiveObject(frame["payload"])
		if item.NativeType == "response_item" {
			nativeType := archiveString(payload, "type")
			item.NativeType += "/" + nativeType
			if id := archiveString(payload, "id"); id != "" {
				item.ID = nativeType + ":" + id
			}
			switch nativeType {
			case "message":
				item.Role = archiveString(payload, "role")
				item.Blocks = archiveContentBlocks(payload["content"], []string{"payload", "content"})
			case "reasoning":
				item.Role = "assistant"
				for _, key := range []string{"summary", "content"} {
					blocks := archiveContentBlocks(payload[key], []string{"payload", key})
					for i := range blocks {
						blocks[i].Type = "reasoning"
					}
					item.Blocks = append(item.Blocks, blocks...)
				}
			case "function_call", "custom_tool_call":
				item.Role = "assistant"
				input, key := payload["arguments"], "arguments"
				if len(input) == 0 {
					input, key = payload["input"], "input"
				}
				item.Blocks = append(item.Blocks, NativeContentBlock{Type: "tool_call", Tool: archiveString(payload, "name"), CallID: archiveString(payload, "call_id"), Input: input, textPath: archiveStringPath(input, "payload", key)})
			case "function_call_output", "custom_tool_call_output":
				item.Role = "tool"
				item.Blocks = append(item.Blocks, NativeContentBlock{Type: "tool_result", CallID: archiveString(payload, "call_id"), Output: payload["output"], textPath: archiveStringPath(payload["output"], "payload", "output")})
			}
		} else if item.NativeType == "compacted" {
			block := NativeContentBlock{Type: "compaction", Text: archiveString(payload, "message"), textPath: []string{"payload", "message"}}
			if block.Text == "" {
				// Newer Codex keeps the summary in replacement_history instead.
				block.Raw = frame["payload"]
			}
			item.Blocks = append(item.Blocks, block)
		}
	}
	if item.Role == "" {
		item.Role = "unknown"
	}
	if len(item.Blocks) == 0 {
		item.Blocks = append(item.Blocks, NativeContentBlock{Type: "unknown", Raw: append(json.RawMessage(nil), raw...)})
	}
	return item, meta, nil
}

// archiveStringPath returns path when value is a JSON string, so a large
// input or output can still be read as text through a text_ref.
func archiveStringPath(value json.RawMessage, path ...string) []string {
	var text string
	if json.Unmarshal(value, &text) != nil {
		return nil
	}
	return path
}

func archiveContentBlocks(raw json.RawMessage, path []string) []NativeContentBlock {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []NativeContentBlock{{Type: "text", Text: text, textPath: append([]string(nil), path...)}}
	}
	var records []json.RawMessage
	if json.Unmarshal(raw, &records) != nil {
		return nil
	}
	blocks := make([]NativeContentBlock, 0, len(records))
	for i, record := range records {
		value := archiveObject(record)
		base := append(append([]string(nil), path...), strconv.Itoa(i))
		block := NativeContentBlock{Type: "unknown", Raw: record}
		switch archiveString(value, "type") {
		case "text", "input_text", "output_text", "summary_text":
			block = NativeContentBlock{Type: "text", Text: archiveString(value, "text"), textPath: append(base, "text")}
		case "thinking", "reasoning":
			block = NativeContentBlock{Type: "reasoning", Text: archiveString(value, "thinking"), textPath: append(base, "thinking")}
			if block.Text == "" {
				block.Text = archiveString(value, "text")
				block.textPath = append(base, "text")
			}
		case "tool_use", "tool_call":
			block = NativeContentBlock{Type: "tool_call", Tool: archiveString(value, "name"), CallID: archiveString(value, "id"), Input: value["input"]}
		case "tool_result":
			block = NativeContentBlock{Type: "tool_result", CallID: archiveString(value, "tool_use_id"), Output: value["content"], textPath: archiveStringPath(value["content"], append(base, "content")...)}
		case "image", "input_image", "image_url":
			source := archiveObject(value["source"])
			block = NativeContentBlock{Type: "image", URL: archiveString(value, "image_url"), MIMEType: archiveString(source, "media_type")}
			if block.URL == "" {
				block.URL = archiveString(source, "url")
			}
		case "document", "file", "input_file":
			block = NativeContentBlock{Type: "file", Name: archiveString(value, "name"), MIMEType: archiveString(value, "mime_type")}
			if block.Name == "" {
				block.Name = archiveString(value, "filename")
			}
		}
		blocks = append(blocks, block)
	}
	return blocks
}

// compactArchiveItem keeps a page within its byte budget. A dropped body stays
// readable: text through text_ref, anything else through the record raw_ref.
func compactArchiveItem(item *NativeHistoryItem, cursor archiveCursor, budget int) {
	textRef := func(block *NativeContentBlock) {
		if len(block.textPath) == 0 {
			block.RawRef = item.RawRef
			return
		}
		c := cursor
		c.Path = block.textPath
		block.TextRef = encodeArchiveCursor(c)
	}
	for i := range item.Blocks {
		block := &item.Blocks[i]
		if len(block.Text) > budget/2 {
			block.Text = ""
			textRef(block)
		}
		if len(block.Raw) > budget {
			block.Raw = nil
			block.RawRef = item.RawRef
		}
		if len(block.Input) > budget || len(block.Output) > budget {
			block.Input = nil
			block.Output = nil
			textRef(block)
			block.RawRef = item.RawRef
		}
		if len(block.URL) > budget {
			block.URL = ""
			block.RawRef = item.RawRef
		}
	}
}

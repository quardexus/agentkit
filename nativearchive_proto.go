// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import "encoding/binary"

type nativeArchiveProtoField struct {
	wire   int
	data   []byte
	number uint64
	offset int
}
type nativeArchiveProto map[int][]nativeArchiveProtoField

// Decode the protobuf wire envelope without generated provider dependencies.
// Provider readers interpret only confirmed field numbers; unknown bytes stay
// available in their native source rather than becoming invented semantics.
func parseNativeArchiveProto(data []byte) (nativeArchiveProto, error) {
	total := len(data)
	fields := nativeArchiveProto{}
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 || tag>>3 > 536870911 {
			return nil, ErrNativeArchiveIO
		}
		data = data[n:]
		field := nativeArchiveProtoField{wire: int(tag & 7)}
		switch field.wire {
		case 0:
			field.number, n = binary.Uvarint(data)
			if n <= 0 {
				return nil, ErrNativeArchiveIO
			}
			data = data[n:]
		case 1:
			if len(data) < 8 {
				return nil, ErrNativeArchiveIO
			}
			field.data = data[:8]
			data = data[8:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, ErrNativeArchiveIO
			}
			data = data[n:]
			if size > uint64(len(data)) {
				return nil, ErrNativeArchiveIO
			}
			field.offset = total - len(data)
			field.data = data[:int(size)]
			data = data[int(size):]
		case 5:
			if len(data) < 4 {
				return nil, ErrNativeArchiveIO
			}
			field.data = data[:4]
			data = data[4:]
		default:
			return nil, ErrNativeArchiveIO
		}
		fields[int(tag>>3)] = append(fields[int(tag>>3)], field)
	}
	return fields, nil
}

func (fields nativeArchiveProto) bytes(number int) [][]byte {
	var result [][]byte
	for _, field := range fields[number] {
		if field.wire == 2 {
			result = append(result, field.data)
		}
	}
	return result
}

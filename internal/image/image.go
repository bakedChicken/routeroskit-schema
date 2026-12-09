// Package image is the memory view of a build's console type files: each file
// loaded at its own address, read in the build's byte order.
package image

import (
	"bytes"
	"encoding/binary"
	"sort"
)

// Segment is a firmware memory region with a base address.
type Segment struct {
	Base uint32
	Data []byte
}

// End returns the address immediately after the segment.
func (segment *Segment) End() uint64 { return uint64(segment.Base) + uint64(len(segment.Data)) }

// Image maps firmware addresses to bytes in its segments.
type Image struct {
	Segs  []Segment // sorted by Base
	Order binary.ByteOrder
}

// New constructs a firmware image with the given byte order.
func New(segs []Segment, bigEndian bool) *Image {
	sort.Slice(segs, func(index, rightIndex int) bool { return segs[index].Base < segs[rightIndex].Base })
	memory := &Image{Segs: segs, Order: binary.LittleEndian}
	if bigEndian {
		memory.Order = binary.BigEndian
	}
	return memory
}

// Seg returns the segment that contains the given address.
func (memory *Image) Seg(address uint32) *Segment {
	index := sort.Search(len(memory.Segs), func(index int) bool { return memory.Segs[index].End() > uint64(address) })
	if index < len(memory.Segs) && memory.Segs[index].Base <= address {
		return &memory.Segs[index]
	}
	return nil
}

// In reports whether the address is inside a loaded file.
func (memory *Image) In(address uint32) bool { return memory.Seg(address) != nil }

func (memory *Image) bytes4(address uint32) []byte {
	segment := memory.Seg(address)
	if segment == nil || uint64(address)+4 > segment.End() {
		return nil
	}
	offset := address - segment.Base
	return segment.Data[offset : offset+4]
}

// U32 reads a word in the build's byte order.
func (memory *Image) U32(address uint32) (uint32, bool) {
	wordBytes := memory.bytes4(address)
	if wordBytes == nil {
		return 0, false
	}
	return memory.Order.Uint32(wordBytes), true
}

// W is U32 with 0 for an unreadable address.
func (memory *Image) W(address uint32) uint32 { word, _ := memory.U32(address); return word }

// LE32 reads a word little-endian whatever the build's byte order.
func (memory *Image) LE32(address uint32) (uint32, bool) {
	wordBytes := memory.bytes4(address)
	if wordBytes == nil {
		return 0, false
	}
	return binary.LittleEndian.Uint32(wordBytes), true
}

// U64 reads two words in the build's byte order.
func (memory *Image) U64(address uint32) uint64 {
	lo, hi := memory.W(address), memory.W(address+4)
	if memory.Order == binary.BigEndian {
		lo, hi = hi, lo
	}
	return uint64(hi)<<32 | uint64(lo)
}

// raw returns the bytes from the address up to the next NUL (or up to the segment's last byte when there is none).
func (memory *Image) raw(address uint32) ([]byte, bool) {
	segment := memory.Seg(address)
	if segment == nil {
		return nil, false
	}
	offset := int(address - segment.Base)
	terminator := bytes.IndexByte(segment.Data[offset:], 0)
	if terminator < 0 {
		if offset >= len(segment.Data)-1 {
			return nil, true
		}
		return segment.Data[offset : len(segment.Data)-1], true
	}
	return segment.Data[offset : offset+terminator], true
}

// Name reads a menu, command or argument name: lower-case letters, digits and ./-_, at most 64 bytes.
func (memory *Image) Name(address uint32) (string, bool) {
	rawText, ok := memory.raw(address)
	if !ok || len(rawText) == 0 || len(rawText) > 64 {
		return "", false
	}
	for index, character := range rawText {
		lower := character >= 'a' && character <= 'z' || character >= '0' && character <= '9'
		if !lower && (index == 0 || (character != '.' && character != '/' && character != '-' && character != '_')) {
			return "", false
		}
	}
	return string(rawText), true
}

// Text reads a printable string of 1 to 69 bytes.
func (memory *Image) Text(address uint32) (string, bool) {
	rawText, ok := memory.raw(address)
	if !ok || len(rawText) == 0 || len(rawText) >= 70 {
		return "", false
	}
	for _, character := range rawText {
		if character < 32 || character >= 127 {
			return "", false
		}
	}
	return string(rawText), true
}

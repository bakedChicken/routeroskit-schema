// Package image is the memory view of a build's console type files: each file
// loaded at its own address, read in the build's byte order.
package image

import (
	"bytes"
	"encoding/binary"
	"sort"
)

type Segment struct {
	Base uint32
	Data []byte
}

func (s *Segment) End() uint64 { return uint64(s.Base) + uint64(len(s.Data)) }

type Image struct {
	Segs  []Segment // sorted by Base
	Order binary.ByteOrder
}

func New(segs []Segment, bigEndian bool) *Image {
	sort.Slice(segs, func(i, j int) bool { return segs[i].Base < segs[j].Base })
	m := &Image{Segs: segs, Order: binary.LittleEndian}
	if bigEndian {
		m.Order = binary.BigEndian
	}
	return m
}

// Seg returns the segment holding address a.
func (m *Image) Seg(a uint32) *Segment {
	i := sort.Search(len(m.Segs), func(i int) bool { return m.Segs[i].End() > uint64(a) })
	if i < len(m.Segs) && m.Segs[i].Base <= a {
		return &m.Segs[i]
	}
	return nil
}

// In reports whether a is inside a loaded file.
func (m *Image) In(a uint32) bool { return m.Seg(a) != nil }

func (m *Image) bytes4(a uint32) []byte {
	s := m.Seg(a)
	if s == nil || uint64(a)+4 > s.End() {
		return nil
	}
	o := a - s.Base
	return s.Data[o : o+4]
}

// U32 reads a word in the build's byte order.
func (m *Image) U32(a uint32) (uint32, bool) {
	b := m.bytes4(a)
	if b == nil {
		return 0, false
	}
	return m.Order.Uint32(b), true
}

// W is U32 with 0 for an unreadable address.
func (m *Image) W(a uint32) uint32 { v, _ := m.U32(a); return v }

// LE32 reads a word little-endian whatever the build's byte order.
func (m *Image) LE32(a uint32) (uint32, bool) {
	b := m.bytes4(a)
	if b == nil {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b), true
}

// U64 reads two words in the build's byte order.
func (m *Image) U64(a uint32) uint64 {
	lo, hi := m.W(a), m.W(a+4)
	if m.Order == binary.BigEndian {
		lo, hi = hi, lo
	}
	return uint64(hi)<<32 | uint64(lo)
}

// raw returns the bytes from a up to the next NUL (or up to the segment's last byte when there is none).
func (m *Image) raw(a uint32) ([]byte, bool) {
	s := m.Seg(a)
	if s == nil {
		return nil, false
	}
	o := int(a - s.Base)
	e := bytes.IndexByte(s.Data[o:], 0)
	if e < 0 {
		if o >= len(s.Data)-1 {
			return nil, true
		}
		return s.Data[o : len(s.Data)-1], true
	}
	return s.Data[o : o+e], true
}

// Name reads a menu, command or argument name: lower-case letters, digits and ./-_, at most 64 bytes.
func (m *Image) Name(a uint32) (string, bool) {
	t, ok := m.raw(a)
	if !ok || len(t) == 0 || len(t) > 64 {
		return "", false
	}
	for i, c := range t {
		lower := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !lower && (i == 0 || (c != '.' && c != '/' && c != '-' && c != '_')) {
			return "", false
		}
	}
	return string(t), true
}

// Text reads a printable string of 1 to 69 bytes.
func (m *Image) Text(a uint32) (string, bool) {
	t, ok := m.raw(a)
	if !ok || len(t) == 0 || len(t) >= 70 {
		return "", false
	}
	for _, c := range t {
		if c < 32 || c >= 127 {
			return "", false
		}
	}
	return string(t), true
}

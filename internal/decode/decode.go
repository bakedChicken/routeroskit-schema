// Package decode names the classes of a build's argument records and decodes
// each argument's type.
//
// Every argument record starts with a class word. Up to 7.25 it is the address
// of the class in the parser binary; from 7.26 it points into a type table at
// the end of the record's own .mem file. Neither carries a name, so classes are
// named from a fixed table of anchors: arguments known to use a class.
//
// Records share a header: +4 flags, +8 extra flags, +12 name. The flag bits
// moved between releases; a build's bit layout is one of the fixed layouts in
// layouts.json, chosen by which one decodes the build's integer ranges and
// matchers without impossible results.
package decode

import (
	"fmt"
	"math/big"

	"github.com/bakedChicken/routeros-schema/internal/image"
	"github.com/bakedChicken/routeros-schema/internal/npk"
)

// Build decodes one build.
type Build struct {
	memory  *image.Image
	version npk.Version
	args    map[string]uint32 // "menu command argument" -> argument record
	lay     layout
	known   map[uint32]string   // class word -> class name
	classes map[classKey]string // also resolves nested records outside the anchor traversal
}

// New names the build's classes and picks its flag layout.
func New(memory *image.Image, version npk.Version, args map[string]uint32, bigEndian bool) (*Build, int, error) {
	decoder := &Build{memory: memory, version: version, args: args}
	if err := decoder.applyDirectAnchors(); err != nil {
		return nil, 0, err
	}
	if err := decoder.selectFlagLayout(bigEndian); err != nil {
		return nil, 0, err
	}
	if err := decoder.applyNestedAnchors(); err != nil {
		return nil, 0, err
	}
	return decoder, decoder.lay.index, nil
}

// Arg decodes one argument's type.
func (decoder *Build) Arg(rec uint32) *Type { return decoder.resolve(rec, 0) }

func s32(value uint32) *big.Int {
	return big.NewInt(int64(int32(value))) // #nosec G115 -- Interpret a 32-bit firmware word as signed two's complement.
}

func s64(value uint64) *big.Int {
	return big.NewInt(int64(value)) // #nosec G115 -- Interpret a 64-bit firmware word as signed two's complement.
}

func u64n(value uint64) *big.Int { return new(big.Int).SetUint64(value) }

func align8(pointerAddr uint32) uint32 {
	if pointerAddr%8 != 0 {
		return pointerAddr + 4
	}
	return pointerAddr
}

// readU32 / readLE / readU64 record a failed read in *ok.
func (decoder *Build) readU32(recordAddr uint32, ok *bool) uint32 {
	value, readOK := decoder.memory.U32(recordAddr)
	*ok = *ok && readOK
	return value
}

func (decoder *Build) readLE(recordAddr uint32, ok *bool) uint32 {
	value, readOK := decoder.memory.LE32(recordAddr)
	*ok = *ok && readOK
	return value
}

func (decoder *Build) readU64(recordAddr uint32, ok *bool) uint64 {
	decoder.readU32(recordAddr, ok)
	decoder.readU32(recordAddr+4, ok)
	return decoder.memory.U64(recordAddr)
}

// These masks apply after the firmware-specific layout translates the flags.
const (
	boundsFull32              = 0x1
	boundsPrecededByWord      = 0x8
	boundsSigned              = 0x20000
	boundsHaveSignedLimits    = 0x800
	boundsSigned64            = 0x40000
	boundsHave64BitDefault    = 0x1000
	boundsPackedBytes         = 0x4000
	boundsExplicit32          = 0x10000
	boundsLittleEndianMinimum = 0x2000
)

// intRange reads the minimum and maximum accepted by an integer argument.
func (decoder *Build) intRange(recordAddr uint32) (mn, mx *big.Int, ok bool) {
	ok = true
	_, pos, _ := decoder.slots(recordAddr)
	ex := decoder.ex(recordAddr)
	if ex&boundsPrecededByWord != 0 {
		pos += 4
	}
	if ex&boundsFull32 != 0 {
		if ex&boundsSigned != 0 {
			return big.NewInt(-1 << 31), big.NewInt(1<<31 - 1), true
		}
		return big.NewInt(0), big.NewInt(1<<32 - 1), true
	}
	if ex&boundsSigned != 0 && ex&boundsHaveSignedLimits != 0 {
		if ex&boundsSigned64 != 0 {
			pos = align8(pos)
			mn, mx = s64(decoder.readU64(pos, &ok)), s64(decoder.readU64(pos+8, &ok))
			return mn, mx, ok
		}
		nativeMax, littleEndianMax := s32(decoder.readU32(pos, &ok)), s32(decoder.readLE(pos, &ok))
		pos = align8(pos + 4)
		mn = s64(decoder.readU64(pos, &ok))
		// big-endian builds store some maxima little-endian
		if ex&boundsPackedBytes != 0 || (nativeMax.Cmp(mn) < 0 && mn.Cmp(littleEndianMax) <= 0) {
			return mn, littleEndianMax, ok
		}
		return mn, nativeMax, ok
	}
	if ex&boundsHave64BitDefault != 0 {
		pos = align8(pos) + 8
	}
	if ex&boundsPackedBytes != 0 {
		classWord := decoder.readLE(pos, &ok)
		return big.NewInt(int64(classWord & 0xff)), big.NewInt(int64(classWord >> 8 & 0xff)), ok
	}
	if ex&boundsExplicit32 != 0 {
		var lo uint32
		if ex&boundsLittleEndianMinimum != 0 {
			lo = decoder.readLE(pos, &ok)
		} else {
			lo = decoder.readU32(pos, &ok)
		}
		return u64n(uint64(lo)), u64n(uint64(decoder.readU32(pos+4, &ok))), ok
	}
	return big.NewInt(0), u64n(1<<64 - 1), true
}

// intRangeBounds decodes an int-range (Start[-End]) argument's bounds; ex 0x1000/0x2000 make the end 64-bit.
func (decoder *Build) intRangeBounds(recordAddr uint32) (mn, mx *big.Int, ok bool) {
	ok = true
	fl, pos, _ := decoder.slots(recordAddr)
	if fl&flagBoundsLate != 0 {
		pos += 4
	} else {
		pos = recordAddr + 24
	}
	lo := decoder.readU32(pos, &ok)
	if decoder.ex(recordAddr)&0x3000 == 0 {
		return u64n(uint64(lo)), u64n(uint64(decoder.readU32(pos+4, &ok))), ok
	}
	return u64n(uint64(lo)), u64n(decoder.readU64(align8(pos+4), &ok)), ok
}

// table reads a reference's table: an id 0xffffxxxx stored little-endian on every architecture, or an address in native order.
func (decoder *Build) table(recordAddr uint32) *uint32 {
	le, ok1 := decoder.memory.LE32(recordAddr)
	nat, ok2 := decoder.memory.U32(recordAddr)
	if !ok1 || !ok2 {
		return nil
	}
	if le>>16 == 0xffff {
		return &le
	}
	return &nat
}

func (decoder *Build) ptrs(arr, ln, limit uint32) []uint32 {
	if arr == 0 || !decoder.memory.In(arr) || ln == 0 || ln%4 != 0 || ln >= limit {
		return nil
	}
	out := []uint32{}
	for index := range ln / 4 {
		if targetAddr, ok := decoder.memory.U32(arr + 4*index); ok && targetAddr != 0 && decoder.memory.In(targetAddr) {
			out = append(out, targetAddr)
		}
	}
	return out
}

// alternatives lists a choice's alternatives: array at +32 (length +36), or at +24 (+28) in 7.15-7.19.
func (decoder *Build) alternatives(recordAddr uint32) []uint32 {
	if alternatives := decoder.ptrs(decoder.memory.W(recordAddr+32), decoder.memory.W(recordAddr+36), 400); len(alternatives) > 0 {
		return alternatives
	}
	return decoder.ptrs(decoder.memory.W(recordAddr+24), decoder.memory.W(recordAddr+28), 400)
}

// array is a union's or set's member array at +16 (length +20); ok when it is a valid array.
func (decoder *Build) array(recordAddr uint32) (arr uint32, count uint32, ok bool) {
	arr, ln := decoder.memory.W(recordAddr+16), decoder.memory.W(recordAddr+20)
	if arr == 0 || !decoder.memory.In(arr) || ln == 0 || ln%4 != 0 || ln >= 64 {
		return arr, 0, false
	}
	return arr, ln / 4, true
}

func (decoder *Build) text(pointerAddr uint32) (string, bool) {
	if pointerAddr == 0 {
		return "", false
	}
	return decoder.memory.Text(pointerAddr)
}

// enumName also accepts a pointer to a NUL byte: an empty token is an
// explicit enum alternative, not a failed read.
func (decoder *Build) enumName(pointerAddr uint32) (string, bool) {
	if name, ok := decoder.text(pointerAddr); ok {
		return name, true
	}
	word, ok := decoder.memory.LE32(pointerAddr)
	return "", pointerAddr != 0 && ok && word&0xff == 0
}

// values tries the current enum table first. Older builds store a pointer
// to the start of the name in the last two words of each entry.
func (decoder *Build) values(record uint32) []string {
	if names := decoder.currentEnumNames(record); len(names) != 0 {
		return names
	}
	for _, tableOffset := range [...]uint32{16, 12} {
		table := decoder.memory.W(record + tableOffset)
		size := decoder.memory.W(record + tableOffset + 4)
		if table == 0 || !decoder.memory.In(table) || size == 0 || size > 20*4096 {
			continue
		}
		for _, entrySize := range [...]uint32{16, 20} {
			if size%entrySize != 0 {
				continue
			}
			var names []string
			for offset := uint32(0); offset < size; offset += entrySize {
				nameStart := decoder.memory.W(table + offset + entrySize - 8)
				name, ok := decoder.enumName(nameStart)
				if !ok {
					break
				}
				names = append(names, name)
			}
			if len(names) == int(size/entrySize) {
				return names
			}
		}
	}
	return nil
}

// From 7.23, each entry contains three words. The second word identifies
// argument references. The third points to the record that supplies the name.
func (decoder *Build) currentEnumNames(record uint32) []string {
	const entrySize = 12
	table, size := decoder.memory.W(record+16), decoder.memory.W(record+20)
	if table == 0 || !decoder.memory.In(table) || size == 0 || size%entrySize != 0 || size > entrySize*4096 {
		return nil
	}
	var names []string
	for offset := uint32(0); offset < size; offset += entrySize {
		entry := table + offset
		target := decoder.memory.W(entry + 8)
		if target == 0 || !decoder.memory.In(target) {
			return nil
		}
		name, ok := decoder.enumName(decoder.memory.W(target + 4))
		if decoder.memory.W(entry+4) == 1 {
			argumentName := decoder.memory.W(target + 12)
			if decoder.kindAt(target) != "" {
				name, ok = decoder.enumName(argumentName)
			} else if !ok {
				name, ok = decoder.memory.Name(argumentName)
			}
		}
		if !ok {
			return nil
		}
		names = append(names, name)
	}
	return names
}

// listElement reads the element record pointer from a list record.
func (decoder *Build) listElement(record uint32) (uint32, bool) {
	element := decoder.memory.W(record + 20)
	return element, element != 0 && decoder.memory.In(element)
}

// tupleMembers preserves each member's position for /t0 and /t1 anchors.
// A zero entry means the record has no readable pointer at that position.
func (decoder *Build) tupleMembers(record uint32) [2]uint32 {
	var members [2]uint32
	for index, offset := range [...]uint32{24, 28} {
		member := decoder.memory.W(record + offset)
		if member != 0 && decoder.memory.In(member) {
			members[index] = member
		}
	}
	return members
}

var leaves = map[string]bool{
	"bool": true, "string": true, "int": true, "duration": true, "ipv4": true, "mac": true, "ipv6-prefix": true,
	"ipv4-range": true, "int-range": true, "datetime": true, "flags": true, "host": true, "ipv6-host": true,
	"item-ref": true, "item-list": true, "file-path": true, "ipv4-prefix": true, "switch": true, "as-number": true,
	"time-offset": true, "menu-path": true, "script": true, "variable-name": true, "value": true, "code": true, "blob": true,
	"condition": true, "filter-expression": true,
}

func unionOrOne(of []*Type) *Type {
	if len(of) == 1 {
		return of[0]
	}
	if of == nil {
		of = []*Type{}
	}
	return &Type{Type: "union", Members: of}
}

const maxDepth = 6

func (decoder *Build) resolve(recordAddr uint32, depth int) *Type {
	classWord, kind, ok := decoder.class(recordAddr)
	if !ok {
		return &Type{Type: "unknown"}
	}
	switch kind {
	case "reference":
		return &Type{Type: "reference", Table: decoder.table(recordAddr + 16)}
	case "enum":
		return &Type{Type: "enum", Values: decoder.values(recordAddr)}
	}
	if (kind == "set" || kind == "union") && depth < maxDepth {
		arr, count, valid := decoder.array(recordAddr)
		if valid && kind == "set" {
			of := make([]*Type, count)
			for index := range of {
				of[index] = decoder.resolveWord(arr+4*uint32(index), depth+1)
			}
			return &Type{Type: "set", Element: unionOrOne(of)}
		}
		if !valid && arr != 0 && decoder.memory.In(arr) && decoder.kindAt(arr) != "" {
			return &Type{Type: "optional", Element: decoder.resolve(arr, depth+1)}
		}
	}
	if kind == "matcher" && depth < maxDepth {
		return decoder.resolveMatcher(recordAddr, depth)
	}
	if depth > maxDepth {
		return &Type{Type: "unknown"}
	}
	switch {
	case leaves[kind]:
		argumentType := &Type{Type: kind}
		var ok bool
		switch kind {
		case "int":
			argumentType.Min, argumentType.Max, ok = decoder.intRange(recordAddr)
		case "int-range":
			argumentType.Min, argumentType.Max, ok = decoder.intRangeBounds(recordAddr)
		}
		if !ok {
			argumentType.Min, argumentType.Max = nil, nil
		}
		return argumentType
	case kind == "choice":
		var out []*Type
		for _, alternativeAddr := range decoder.alternatives(recordAddr) {
			switch decoder.kindAt(alternativeAddr) {
			case "enum":
				out = append(out, &Type{Type: "enum", Values: decoder.values(alternativeAddr)})
			case "reference":
				out = append(out, &Type{Type: "reference", Table: decoder.table(alternativeAddr + 16)})
			default:
				out = append(out, decoder.resolve(alternativeAddr, depth+1))
			}
		}
		return unionOrOne(out)
	case kind == "union" || kind == "set":
		if arr, count, valid := decoder.array(recordAddr); valid {
			of := make([]*Type, count)
			for index := range of {
				of[index] = decoder.resolveWord(arr+4*uint32(index), depth+1)
			}
			return &Type{Type: "union", Members: of}
		}
	case kind == "list":
		if elementAddr, ok := decoder.listElement(recordAddr); ok {
			return &Type{Type: "list", Element: decoder.resolve(elementAddr, depth+1)}
		}
	case kind == "tuple":
		of := []*Type{}
		for _, memberAddr := range decoder.tupleMembers(recordAddr) {
			if memberAddr != 0 {
				of = append(of, decoder.resolve(memberAddr, depth+1))
			}
		}
		return &Type{Type: "tuple", Members: of}
	}
	if kind != "" {
		return &Type{Type: "unknown", Class: kind}
	}
	return &Type{Type: "unknown", Class: fmt.Sprintf("%#x", classWord)}
}

// resolveWord resolves the record whose address is stored at pointerAddr.
func (decoder *Build) resolveWord(pointerAddr uint32, depth int) *Type {
	recordAddr, ok := decoder.memory.U32(pointerAddr)
	if !ok {
		return &Type{Type: "unknown"}
	}
	return decoder.resolve(recordAddr, depth)
}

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
	_ "embed"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/bakedChicken/routeros-schema/internal/image"
	"github.com/bakedChicken/routeros-schema/internal/npk"
)

//go:embed anchors.json
var anchorsJSON []byte

//go:embed layouts.json
var layoutsJSON []byte

type anchor struct {
	Arg     string `json:"arg"`  // "menu command argument"
	Path    string `json:"path"` // where in the argument's type: "" the argument itself, else e.g. "/alt0", "/u1", "/elem", "/t0", "/inner"
	Since   string `json:"since"`
	Until   string `json:"until"`
	Variant bool   `json:"variant"` // an alternative spelling of the class in the versions it covers: may differ from the class's other anchors
}

type layoutJSON struct {
	Flags map[string]int `json:"flags"`
	Ex    map[string]int `json:"ex"`
}

var (
	anchors map[string][]anchor
	layouts []layoutJSON
)

func init() {
	if err := json.Unmarshal(anchorsJSON, &anchors); err != nil {
		panic(err)
	}
	if err := json.Unmarshal(layoutsJSON, &layouts); err != nil {
		panic(err)
	}
}

// Header slots: words after the header, present when their flag is set, in this order.
var slotOrder = []uint32{0x800, 0x1000, 0x2000, 0x4000, 0x4000000, 0x8000000, 0x10000000, 0x20000000}

const (
	flagLongHeader = 0x8        // header is 24 bytes, not 20
	flagBoundsLate = 0x10       // int-range: bounds follow one word after the slots
	flagFullRange  = 0x80000000 // pseudo-bit: older layouts mark "full range" in the flags word
	slotMatcher    = 0x8000000  // matcher: pointer into the inner type
)

type bitmap [32]int8 // raw bit -> meaning bit, -1 for none

func (m *bitmap) tr(v uint32) uint32 {
	var o uint32
	for i := 0; i < 32; i++ {
		if v>>i&1 != 0 && m[i] >= 0 {
			o |= 1 << m[i]
		}
	}
	return o
}

type layout struct {
	index         int
	flags, ex     bitmap
	signedImplied bool // no separate signed bit: "signed" (0x20000) implies 0x800
}

func makeLayout(i int, bigEndian bool) layout {
	l := layout{index: i}
	for k := range l.flags {
		l.flags[k], l.ex[k] = -1, -1
	}
	swap := func(b int) int {
		if bigEndian {
			return (3-b/8)*8 + b%8
		}
		return b
	}
	fill := func(dst *bitmap, src map[string]int) {
		for k, v := range src {
			var b int
			fmt.Sscan(k, &b)
			dst[swap(b)] = int8(v)
		}
	}
	fill(&l.flags, layouts[i].Flags)
	fill(&l.ex, layouts[i].Ex)
	l.signedImplied = true
	for _, v := range layouts[i].Ex {
		if v == 11 {
			l.signedImplied = false
		}
	}
	return l
}

type classKey struct {
	slot bool // 7.26 on: distance from the end of the class word's own file
	v    uint64
}

type stepWord struct {
	path string
	word uint32
	ok   bool
}

// Build decodes one build.
type Build struct {
	m       *image.Image
	version npk.Version
	args    map[string]uint32 // "menu command argument" -> argument record
	lay     layout
	known   map[uint32]string   // class word -> class name
	classes map[classKey]string // also resolves nested records outside the anchor traversal
}

func (b *Build) ckey(w uint32) classKey {
	if s := b.m.Seg(w); s != nil {
		return classKey{true, s.End() - uint64(w)}
	}
	return classKey{false, uint64(w)}
}

func (b *Build) class(a uint32) (uint32, string, bool) {
	w, ok := b.m.U32(a)
	if !ok {
		return 0, "", false
	}
	k := b.known[w]
	if k == "" && len(b.classes) != 0 {
		k = b.classes[b.ckey(w)]
	}
	return w, k, true
}

func (b *Build) kindAt(a uint32) string { _, k, _ := b.class(a); return k }

func (b *Build) slots(a uint32) (fl, pos uint32, sl map[uint32]uint32) {
	fl = b.lay.flags.tr(b.m.W(a + 4))
	pos = a + 20
	if fl&flagLongHeader != 0 {
		pos = a + 24
	}
	sl = map[uint32]uint32{}
	for _, bit := range slotOrder {
		if fl&bit != 0 {
			sl[bit] = pos
			pos += 4
		}
	}
	return fl, pos, sl
}

func (b *Build) ex(a uint32) uint32 {
	x := b.lay.ex.tr(b.m.W(a + 8))
	if b.lay.flags.tr(b.m.W(a+4))&flagFullRange != 0 {
		x |= 0x1
	}
	if b.lay.signedImplied && x&0x20000 != 0 {
		x |= 0x800
	}
	return x
}

func s32(v uint32) *big.Int  { return big.NewInt(int64(int32(v))) }
func s64(v uint64) *big.Int  { return big.NewInt(int64(v)) }
func u64n(v uint64) *big.Int { return new(big.Int).SetUint64(v) }

func align8(p uint32) uint32 {
	if p%8 != 0 {
		return p + 4
	}
	return p
}

// readU32 / readLE / readU64 record a failed read in *ok.
func (b *Build) readU32(a uint32, ok *bool) uint32 {
	v, k := b.m.U32(a)
	*ok = *ok && k
	return v
}

func (b *Build) readLE(a uint32, ok *bool) uint32 {
	v, k := b.m.LE32(a)
	*ok = *ok && k
	return v
}

func (b *Build) readU64(a uint32, ok *bool) uint64 {
	b.readU32(a, ok)
	b.readU32(a+4, ok)
	return b.m.U64(a)
}

// intRange decodes an int's bounds (ex flags: 0x1 full 32-bit range, 0x20000 signed, 0x800 signed bounds,
// 0x40000 signed 64-bit bounds, 0x1000 64-bit default value first, 0x4000 byte bounds, 0x10000 32-bit bounds).
func (b *Build) intRange(a uint32) (mn, mx *big.Int, ok bool) {
	ok = true
	_, pos, _ := b.slots(a)
	ex := b.ex(a)
	if ex&0x8 != 0 {
		pos += 4
	}
	if ex&0x1 != 0 {
		if ex&0x20000 != 0 {
			return big.NewInt(-1 << 31), big.NewInt(1<<31 - 1), true
		}
		return big.NewInt(0), big.NewInt(1<<32 - 1), true
	}
	if ex&0x20000 != 0 && ex&0x800 != 0 {
		if ex&0x40000 != 0 {
			pos = align8(pos)
			mn, mx = s64(b.readU64(pos, &ok)), s64(b.readU64(pos+8, &ok))
			return mn, mx, ok
		}
		mb, ml := s32(b.readU32(pos, &ok)), s32(b.readLE(pos, &ok))
		pos = align8(pos + 4)
		mn = s64(b.readU64(pos, &ok))
		// big-endian builds store some maxima little-endian
		if ex&0x4000 != 0 || (mb.Cmp(mn) < 0 && mn.Cmp(ml) <= 0) {
			return mn, ml, ok
		}
		return mn, mb, ok
	}
	if ex&0x1000 != 0 {
		pos = align8(pos) + 8
	}
	if ex&0x4000 != 0 {
		w := b.readLE(pos, &ok)
		return big.NewInt(int64(w & 0xff)), big.NewInt(int64(w >> 8 & 0xff)), ok
	}
	if ex&0x10000 != 0 {
		var lo uint32
		if ex&0x2000 != 0 {
			lo = b.readLE(pos, &ok)
		} else {
			lo = b.readU32(pos, &ok)
		}
		return u64n(uint64(lo)), u64n(uint64(b.readU32(pos+4, &ok))), ok
	}
	return big.NewInt(0), u64n(1<<64 - 1), true
}

// intRangeBounds decodes an int-range (Start[-End]) argument's bounds; ex 0x1000/0x2000 make the end 64-bit.
func (b *Build) intRangeBounds(a uint32) (mn, mx *big.Int, ok bool) {
	ok = true
	fl, pos, _ := b.slots(a)
	if fl&flagBoundsLate != 0 {
		pos += 4
	} else {
		pos = a + 24
	}
	lo := b.readU32(pos, &ok)
	if b.ex(a)&0x3000 == 0 {
		return u64n(uint64(lo)), u64n(uint64(b.readU32(pos+4, &ok))), ok
	}
	return u64n(uint64(lo)), u64n(b.readU64(align8(pos+4), &ok)), ok
}

// table reads a reference's table: an id 0xffffxxxx stored little-endian on every architecture, or an address in native order.
func (b *Build) table(a uint32) *uint32 {
	le, ok1 := b.m.LE32(a)
	nat, ok2 := b.m.U32(a)
	if !ok1 || !ok2 {
		return nil
	}
	if le>>16 == 0xffff {
		return &le
	}
	return &nat
}

func (b *Build) ptrs(arr uint32, ln uint32, max uint32) []uint32 {
	if arr == 0 || !b.m.In(arr) || ln == 0 || ln%4 != 0 || ln >= max {
		return nil
	}
	out := []uint32{}
	for i := uint32(0); i < ln/4; i++ {
		if o, ok := b.m.U32(arr + 4*i); ok && o != 0 && b.m.In(o) {
			out = append(out, o)
		}
	}
	return out
}

// alternatives lists a choice's alternatives: array at +32 (length +36), or at +24 (+28) in 7.15-7.19.
func (b *Build) alternatives(a uint32) []uint32 {
	if r := b.ptrs(b.m.W(a+32), b.m.W(a+36), 400); len(r) > 0 {
		return r
	}
	return b.ptrs(b.m.W(a+24), b.m.W(a+28), 400)
}

// array is a union's or set's member array at +16 (length +20); ok when it is a valid array.
func (b *Build) array(a uint32) (arr uint32, n uint32, ok bool) {
	arr, ln := b.m.W(a+16), b.m.W(a+20)
	if arr == 0 || !b.m.In(arr) || ln == 0 || ln%4 != 0 || ln >= 64 {
		return arr, 0, false
	}
	return arr, ln / 4, true
}

func (b *Build) text(p uint32) (string, bool) {
	if p == 0 {
		return "", false
	}
	return b.m.Text(p)
}

// enumName also accepts a pointer to a NUL byte: an empty token is an
// explicit enum alternative, not a failed read.
func (b *Build) enumName(p uint32) (string, bool) {
	if name, ok := b.text(p); ok {
		return name, true
	}
	w, ok := b.m.LE32(p)
	return "", p != 0 && ok && byte(w) == 0
}

// values reads an enum's names. 7.23 on: entries of 12 bytes at +16 (length +20), name record at +8.
// Earlier: entries (value..., name start, name end) of 16 or 20 bytes, array at +16 or +12.
func (b *Build) values(o uint32) []string {
	if arr, ln := b.m.W(o+16), b.m.W(o+20); arr != 0 && b.m.In(arr) && ln != 0 && ln%12 == 0 && ln <= 12*4096 {
		var out []string
		for i := uint32(0); i < ln/12; i++ {
			e := b.m.W(arr + 12*i + 8)
			if e == 0 || !b.m.In(e) {
				out = nil
				break
			}
			n, ok := b.enumName(b.m.W(e + 4))
			if b.m.W(arr+12*i+4) == 1 && b.kindAt(e) != "" {
				// Column enums can point to an argument record rather than
				// a plain name; the name pointer is then in the record header.
				n, ok = b.enumName(b.m.W(e + 12))
			}
			if !ok {
				out = nil
				break
			}
			out = append(out, n)
		}
		if len(out) > 0 {
			return out
		}
	}
	for _, poff := range []uint32{16, 12} {
		arr, ln := b.m.W(o+poff), b.m.W(o+poff+4)
		if arr == 0 || !b.m.In(arr) || ln == 0 || ln > 20*4096 {
			continue
		}
		for _, st := range []uint32{16, 20} {
			if ln%st != 0 {
				continue
			}
			var out []string
			for k := uint32(0); k < ln/st; k++ {
				n, ok := b.enumName(b.m.W(arr + st*k + st - 8))
				if !ok {
					out = nil
					break
				}
				out = append(out, n)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

// matcherInner finds a matcher's inner type: the named record that the matcher's slot points just past.
func (b *Build) matcherInner(a uint32) (uint32, bool) {
	_, _, sl := b.slots(a)
	p, has := sl[slotMatcher]
	if !has {
		return 0, false
	}
	ip := b.m.W(p)
	if ip == 0 || !b.m.In(ip) {
		return 0, false
	}
	for k := uint32(3); k < 40; k++ {
		s := ip - 4*k
		if b.kindAt(s) == "" {
			continue
		}
		if _, ok := b.text(b.m.W(s + 12)); ok {
			return s, true
		}
	}
	return 0, false
}

// A matcher may wrap a single negatable argument or compose several records
// into a mini-grammar. The component table uses 52- or 48-byte rows. Its first
// pointer addresses the syntax bytes (inline or pooled), and one of its last
// two words points to the type record.
type matcherPart struct {
	rec      uint32
	name     string
	prefix   string
	syntax   uint32
	literal  string
	optional bool
}

func (b *Build) matcherParts(a uint32) []matcherPart {
	base, size := b.m.W(a+16), b.m.W(a+20)
	seg := b.m.Seg(base)
	if seg == nil || size == 0 || uint64(base)+uint64(size) > seg.End() || uint64(base)+uint64(size) >= 1<<32 {
		return nil
	}
	var out []matcherPart
	for _, stride := range []uint32{52, 48} {
		if size%stride != 0 || size/stride > 64 {
			continue
		}
		if parts := b.matcherRows(a, base, size, stride); parts != nil {
			if out != nil {
				return nil // two layouts passed; don't guess
			}
			out = parts
		}
	}
	return out
}

func (b *Build) matcherRows(a, base, size, stride uint32) []matcherPart {
	parts := make([]matcherPart, 0, size/stride)
	for pos := base; pos < base+size; pos += stride {
		head := b.m.W(pos)
		first, second := b.m.W(pos+stride-8), b.m.W(pos+stride-4)
		inFirst, inSecond := b.m.In(first), b.m.In(second)
		if first == 0 && second == 0 && head != 0 {
			// A fixed keyword (e.g. the old routing-filter "jump")
			// needs no type record and is stored in the syntax string.
			literal, ok := b.m.Name(head)
			if !ok {
				// Early routing filters put the adjacent delimiter
				// in the keyword row ("select>" or "chain>").
				keyword, named := b.m.Name(b.m.W(a + 12))
				literal, ok = b.text(head)
				ok = ok && named && literal == keyword+">"
			}
			if ok {
				parts = append(parts, matcherPart{literal: literal})
				continue
			}
		}
		if head == 0 || inFirst == inSecond {
			return nil
		}
		rec := first
		if inSecond {
			rec = second
		}
		if rec&3 != 0 || b.m.Seg(rec) != b.m.Seg(rec+12) || b.m.W(rec) == 0 {
			return nil
		}
		part := matcherPart{rec: rec}
		if head < rec && rec-head <= 4 && b.m.Seg(head) == b.m.Seg(rec) {
			// Inline syntax is bytes, not a native-endian word. Don't include
			// padding before the start of an unaligned token.
			syntax, ok := b.m.LE32(rec - 4)
			if !ok {
				return nil
			}
			part.syntax = syntax >> ((4 - (rec - head)) * 8)
			if part.syntax >= 0x20 && part.syntax <= 0x7e {
				part.prefix, part.syntax = string(rune(part.syntax)), 0
			}
		} else if str, ok := b.text(head); ok {
			part.prefix = str
		} else if w, ok := b.m.LE32(head); !ok || byte(w) != 0 {
			return nil
		}
		name, named := b.m.Name(b.m.W(rec + 12))
		part.name = name
		mode := b.m.W(pos + 4)
		if inSecond && (!named || mode == 2) && (part.prefix == "!" || part.syntax == '!'<<8) {
			part.literal, part.optional = "!", true
		} else if inSecond && (part.prefix == "-" || part.prefix == "+") && mode == 2 {
			part.literal, part.optional = part.prefix, true
		} else if !named {
			return nil
		}
		parts = append(parts, part)
	}
	return parts
}

func (b *Build) resolveMatcher(a uint32, depth int) *Type {
	if parts := b.matcherParts(a); len(parts) != 0 {
		if len(parts) == 2 && parts[0].literal == "!" && parts[1].literal == "" && parts[1].prefix == "" && parts[1].syntax == 0 {
			return &Type{Type: "negatable", Of: b.resolve(parts[1].rec, depth+1)}
		}
		of := make([]*Type, 0, len(parts))
		for i := 0; i < len(parts); {
			part := parts[i]
			if part.literal != "" && !part.optional {
				of = append(of, &Type{Type: "literal", Literal: part.literal})
				i++
				continue
			}
			if part.literal != "" {
				var tokens []*Type
				for i < len(parts) && parts[i].literal != "" && parts[i].optional {
					tokens = append(tokens, &Type{Type: "literal", Literal: parts[i].literal})
					i++
				}
				of = append(of, &Type{Type: "optional", Of: unionOrOne(tokens)})
				continue
			}
			t := b.resolve(part.rec, depth+1)
			t.Name = part.name
			t.Prefix = part.prefix
			t.SyntaxWord = part.syntax
			of = append(of, t)
			i++
		}
		return &Type{Type: "pattern", Of: of}
	}
	if s, ok := b.matcherInner(a); ok {
		return &Type{Type: "negatable", Of: b.resolve(s, depth+1)}
	}
	return &Type{Type: "unknown", Class: "matcher"}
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
	return &Type{Type: "union", Of: of}
}

const maxDepth = 6

func (b *Build) resolveAt(p uint32, depth int) *Type {
	return b.resolve(p, depth)
}

func (b *Build) resolve(a uint32, depth int) *Type {
	w, k, ok := b.class(a)
	if !ok {
		return &Type{Type: "unknown"}
	}
	switch {
	case k == "reference":
		return &Type{Type: "reference", Table: b.table(a + 16)}
	case k == "enum":
		return &Type{Type: "enum", Values: b.values(a)}
	}
	if (k == "set" || k == "union") && depth < maxDepth {
		arr, n, valid := b.array(a)
		if valid && k == "set" {
			of := make([]*Type, n)
			for i := range of {
				of[i] = b.resolveWord(arr+4*uint32(i), depth+1)
			}
			return &Type{Type: "set", Of: unionOrOne(of)}
		}
		if !valid && arr != 0 && b.m.In(arr) && b.kindAt(arr) != "" {
			return &Type{Type: "optional", Of: b.resolve(arr, depth+1)}
		}
	}
	if k == "matcher" && depth < maxDepth {
		return b.resolveMatcher(a, depth)
	}
	if depth > maxDepth {
		return &Type{Type: "unknown"}
	}
	switch {
	case leaves[k]:
		t := &Type{Type: k}
		var ok bool
		switch k {
		case "int":
			t.Min, t.Max, ok = b.intRange(a)
		case "int-range":
			t.Min, t.Max, ok = b.intRangeBounds(a)
		}
		if !ok {
			t.Min, t.Max = nil, nil
		}
		return t
	case k == "choice":
		var out []*Type
		for _, o := range b.alternatives(a) {
			switch b.kindAt(o) {
			case "enum":
				out = append(out, &Type{Type: "enum", Values: b.values(o)})
			case "reference":
				out = append(out, &Type{Type: "reference", Table: b.table(o + 16)})
			default:
				out = append(out, b.resolve(o, depth+1))
			}
		}
		return unionOrOne(out)
	case k == "union" || k == "set":
		if arr, n, valid := b.array(a); valid {
			of := make([]*Type, n)
			for i := range of {
				of[i] = b.resolveWord(arr+4*uint32(i), depth+1)
			}
			return &Type{Type: "union", Of: of}
		}
	case k == "list":
		if e := b.m.W(a + 20); e != 0 && b.m.In(e) {
			return &Type{Type: "list", Of: b.resolve(e, depth+1)}
		}
	case k == "tuple":
		of := []*Type{}
		for _, off := range []uint32{24, 28} {
			if p := b.m.W(a + off); p != 0 && b.m.In(p) {
				of = append(of, b.resolve(p, depth+1))
			}
		}
		return &Type{Type: "tuple", Of: of}
	}
	if k != "" {
		return &Type{Type: "unknown", Class: k}
	}
	return &Type{Type: "unknown", Class: fmt.Sprintf("%#x", w)}
}

// resolveWord resolves the record whose address is stored at p.
func (b *Build) resolveWord(p uint32, depth int) *Type {
	a, ok := b.m.U32(p)
	if !ok {
		return &Type{Type: "unknown"}
	}
	return b.resolve(a, depth)
}

// steps lists the classes along an argument's type: (path, class word) for the argument and its parts.
func (b *Build) steps(a uint32, path string, depth int, out []stepWord) []stepWord {
	w, ok := b.m.U32(a)
	out = append(out, stepWord{path, w, ok})
	if depth >= maxDepth {
		return out
	}
	switch b.kindAt(a) {
	case "choice":
		for i, o := range b.alternatives(a) {
			out = b.steps(o, fmt.Sprintf("%s/alt%d", path, i), depth+1, out)
		}
	case "union", "set":
		if arr, n, valid := b.array(a); valid {
			for i := uint32(0); i < n; i++ {
				if e, ok := b.m.U32(arr + 4*i); ok {
					out = b.steps(e, fmt.Sprintf("%s/u%d", path, i), depth+1, out)
				}
			}
		}
	case "list":
		if e := b.m.W(a + 20); e != 0 && b.m.In(e) {
			out = b.steps(e, path+"/elem", depth+1, out)
		}
	case "tuple":
		for i, off := range []uint32{24, 28} {
			if p := b.m.W(a + off); p != 0 && b.m.In(p) {
				out = b.steps(p, fmt.Sprintf("%s/t%d", path, i), depth+1, out)
			}
		}
	case "matcher":
		for i, part := range b.matcherParts(a) {
			if part.literal == "" {
				out = b.steps(part.rec, fmt.Sprintf("%s/part%d", path, i), depth+1, out)
			}
		}
		if s, ok := b.matcherInner(a); ok {
			out = b.steps(s, path+"/inner", depth+1, out)
		}
	}
	return out
}

func isSetOrAdd(arg string) bool {
	f := strings.SplitN(arg, " ", 3)
	return len(f) == 3 && (f[1] == "set" || f[1] == "add")
}

func (b *Build) sortedArgs() []string {
	out := make([]string, 0, len(b.args))
	for k := range b.args {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// name applies the anchors until the names stop changing. Anchors below the argument itself need the
// steps of set/add arguments, which need the names found so far.
func (b *Build) name(maxRounds int) error {
	names := map[classKey]string{}
	steps := map[string][]stepWord{}
	kinds := make([]string, 0, len(anchors))
	for k := range anchors {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for rnd := 0; rnd < maxRounds; rnd++ {
		before := len(names)
		for _, kind := range kinds {
			got, variants := map[classKey]bool{}, map[classKey]bool{}
			for _, an := range anchors[kind] {
				if an.Since != "" {
					v, err := npk.ParseVersion(an.Since)
					if err != nil {
						return err
					}
					if b.version.Less(v) {
						continue
					}
				}
				if an.Until != "" {
					v, err := npk.ParseVersion(an.Until)
					if err != nil {
						return err
					}
					if v.Less(b.version) {
						continue
					}
				}
				var w uint32
				var found bool
				if an.Path == "" {
					if rec, ok := b.args[an.Arg]; ok {
						w, found = b.m.U32(rec)
					}
				} else {
					for _, s := range steps[an.Arg] { // the last step with this path counts
						if s.path == an.Path {
							w, found = s.word, s.ok
						}
					}
				}
				if !found {
					continue
				}
				if an.Variant {
					variants[b.ckey(w)] = true
				} else {
					got[b.ckey(w)] = true
				}
			}
			if len(got) > 1 {
				return fmt.Errorf("class %s: its anchors name %d different classes", kind, len(got))
			}
			for g := range got {
				variants[g] = true
			}
			for g := range variants {
				if old, ok := names[g]; ok && old != kind {
					return fmt.Errorf("class %s: anchored to the class already named %s", kind, old)
				}
				names[g] = kind
			}
		}
		words := map[uint32]bool{}
		for _, rec := range b.args {
			if w, ok := b.m.U32(rec); ok {
				words[w] = true
			}
		}
		for _, ss := range steps {
			for _, s := range ss {
				if s.ok {
					words[s.word] = true
				}
			}
		}
		b.classes = names
		b.known = map[uint32]string{}
		for w := range words {
			if k, ok := names[b.ckey(w)]; ok {
				b.known[w] = k
			}
		}
		if rnd > 0 && len(names) == before {
			return nil
		}
		if maxRounds == 1 {
			return nil
		}
		steps = map[string][]stepWord{}
		for _, arg := range b.sortedArgs() {
			if isSetOrAdd(arg) {
				steps[arg] = b.steps(b.args[arg], "", 0, nil)
			}
		}
	}
	return nil
}

// pickLayout decodes every int and matcher argument under each layout and keeps the one with the fewest
// impossible results: int bounds with min > max, a matcher without its inner-type slot.
func (b *Build) pickLayout(bigEndian bool) error {
	bad := make([]int, len(layouts))
	for i := range layouts {
		b.lay = makeLayout(i, bigEndian)
		for _, rec := range b.args {
			switch b.kindAt(rec) {
			case "int":
				mn, mx, ok := b.intRange(rec)
				if !ok || mn.Cmp(mx) > 0 {
					bad[i]++
				}
			case "matcher":
				_, _, sl := b.slots(rec)
				p, has := sl[slotMatcher]
				if !has || !b.m.In(b.m.W(p)) {
					bad[i]++
				}
			}
		}
	}
	best := 0
	for i := range bad {
		if bad[i] < bad[best] {
			best = i
		}
	}
	for i := range bad {
		if i != best && bad[i] == bad[best] {
			return fmt.Errorf("flag layouts %d and %d fit equally (%d impossible values each)", best, i, bad[best])
		}
	}
	b.lay = makeLayout(best, bigEndian)
	return nil
}

// New names the build's classes and picks its flag layout.
func New(m *image.Image, version npk.Version, args map[string]uint32, bigEndian bool) (*Build, int, error) {
	b := &Build{m: m, version: version, args: args}
	if err := b.name(1); err != nil { // the arguments' own classes: enough to pick the layout
		return nil, 0, err
	}
	if err := b.pickLayout(bigEndian); err != nil {
		return nil, 0, err
	}
	if err := b.name(maxDepth); err != nil {
		return nil, 0, err
	}
	return b, b.lay.index, nil
}

// Arg decodes one argument's type.
func (b *Build) Arg(rec uint32) *Type { return b.resolve(rec, 0) }

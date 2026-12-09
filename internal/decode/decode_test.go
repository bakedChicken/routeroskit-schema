package decode

import (
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/bakedChicken/routeros-schema/internal/image"
)

func TestTables(test *testing.T) {
	if len(layouts) != 9 {
		test.Fatalf("%d layouts", len(layouts))
	}
	for kind, as := range anchors {
		if len(as) == 0 {
			test.Errorf("%s: no anchors", kind)
		}
	}
}

// A big-endian build stores the flags word byte-swapped relative to the layout tables.
func TestBigEndianLayout(test *testing.T) {
	le, be := makeLayout(8, false), makeLayout(8, true)
	for bit := range 32 {
		swapped := (3-bit/8)*8 + bit%8
		if le.flags.tr(1<<bit) != be.flags.tr(1<<swapped) {
			test.Errorf("bit %d", bit)
		}
	}
}

// The two argument classes describe different expressions; neither is a bool
// literal or an arbitrary string. A matching class word can also appear on
// other commands in the same build.
func TestConditionAndFilterClasses(test *testing.T) {
	const base = uint32(0x1000)
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:], 0x2000)
	binary.LittleEndian.PutUint32(data[4:], 0x3000)
	binary.LittleEndian.PutUint32(data[8:], 0x3000)

	decoder := &Build{
		memory: image.New([]image.Segment{{Base: base, Data: data}}, false),
		args: map[string]uint32{
			"/ if condition":          base,
			"/ip/address find where":  base + 4,
			"/ip/address print where": base + 8,
		},
	}
	if err := decoder.applyDirectAnchors(); err != nil {
		test.Fatal(err)
	}
	for addr, want := range map[uint32]string{
		base: "condition", base + 4: "filter-expression", base + 8: "filter-expression",
	} {
		if got := decoder.Arg(addr).Type; got != want {
			test.Errorf("type at %#x = %q, want %q", addr, got, want)
		}
	}
}

func TestMatcherPattern(test *testing.T) {
	for _, tt := range []struct {
		name      string
		row       uint32
		order     binary.ByteOrder
		bigEndian bool
	}{
		{"inline-52-little", 52, binary.LittleEndian, false},
		{"pooled-48-big", 48, binary.BigEndian, true},
	} {
		test.Run(tt.name, func(test *testing.T) {
			const base, recordAddr, table = uint32(0x1000), uint32(0x1000), uint32(0x1040)
			const r1, r2 = uint32(0x1104), uint32(0x1144)
			const n1, n2 = uint32(0x1200), uint32(0x1220)
			data := make([]byte, 0x300)
			put := func(at, value uint32) { tt.order.PutUint32(data[at-base:], value) }
			put(recordAddr, 0x2000)
			put(recordAddr+16, table)
			put(recordAddr+20, tt.row*2)
			put(r1, 0x2004)
			put(r1+12, n1)
			copy(data[n1-base:], "start")
			put(r2, 0x2004)
			put(r2+12, n2)
			copy(data[n2-base:], "end")
			put(table+tt.row-8, r1)
			put(table+2*tt.row-8, r2)
			if tt.row == 52 {
				put(table, r1-4)
				put(table+tt.row, r2-3) // deliberately unaligned token
				copy(data[r2-3-base:], "-")
			} else {
				put(table, 0x1240)
				put(table+tt.row, 0x1250)
				copy(data[0x1250-base:], "-")
			}
			decoder := Build{
				memory: image.New([]image.Segment{{Base: base, Data: data}}, tt.bigEndian),
				known:  map[uint32]string{0x2000: "matcher", 0x2004: "duration"},
			}
			got := decoder.Arg(recordAddr)
			parts := got.Members
			if got.Type != "pattern" || len(parts) != 2 {
				test.Fatalf("matcher did not decode to two typed fields: %+v", got)
			}
			if parts[0].Name != "start" || parts[0].Type != "duration" || parts[0].Prefix != "" ||
				parts[1].Name != "end" || parts[1].Type != "duration" || parts[1].Prefix != "-" {
				test.Fatalf("wrong components: %+v, %+v", parts[0], parts[1])
			}
			put(table+2*tt.row-8, 0) // missing typed component is a decoding error
			if got := decoder.Arg(recordAddr); got.Type != "unknown" {
				test.Fatalf("undecodable matcher was accepted: %+v", got)
			}
		})
	}
}

func TestClassResolutionUsesBuildSlotForUnseenWord(test *testing.T) {
	one, two := make([]byte, 16), make([]byte, 16)
	binary.LittleEndian.PutUint32(two, 0x200c)
	decoder := Build{
		memory:  image.New([]image.Segment{{Base: 0x1000, Data: one}, {Base: 0x2000, Data: two}}, false),
		classes: map[classKey]string{{slot: true, keyValue: 4}: "file-path"},
		known:   map[uint32]string{0x100c: "file-path"},
	}
	if got := decoder.Arg(0x2000).Type; got != "file-path" {
		test.Fatalf("equivalent unseen class = %q, want file-path", got)
	}
}

func TestEnumCanContainEmptyToken(test *testing.T) {
	const base = uint32(0x1000)
	data := make([]byte, 128)
	put := func(off, value uint32) { binary.LittleEndian.PutUint32(data[off:], value) }
	const table, empty, none = 32, 96, 100
	put(12, base+table)
	put(16, 32)
	put(table+8, base+empty)
	put(table+12, base+empty+1)
	put(table+16+8, base+none)
	put(table+16+12, base+none+5)
	copy(data[none:], "none")
	decoder := Build{memory: image.New([]image.Segment{{Base: base, Data: data}}, false)}
	got := decoder.values(base)
	if len(got) != 2 || got[0] != "" || got[1] != "none" {
		test.Fatalf("old enum values = %q, want empty token and none", got)
	}
}

func TestColumnEnumReadsReferencedArgumentName(test *testing.T) {
	const base = uint32(0x1000)
	data := make([]byte, 128)
	put := func(off, value uint32) { binary.LittleEndian.PutUint32(data[off:], value) }
	const table, rec, name = 32, 64, 96
	put(16, base+table)
	put(20, 12)
	put(table+4, 1)
	put(table+8, base+rec)
	put(rec, 0x2000)
	put(rec+12, base+name)
	copy(data[name:], "status")
	for _, known := range []map[uint32]string{nil, {0x2000: "string"}} {
		decoder := Build{memory: image.New([]image.Segment{{Base: base, Data: data}}, false), known: known}
		got := decoder.values(base)
		if len(got) != 1 || got[0] != "status" {
			test.Fatalf("column enum = %q with classes %v, want status", got, known)
		}
	}
}

// A missing first tuple member must leave the second at /t1 for anchors.
// JSON includes only the members found, in their original order.
func TestNestedListWithSparseTuple(test *testing.T) {
	const list, tuple, value = 0x1000, 0x1020, 0x1040
	data := make([]byte, 0x44)
	put := func(address, word uint32) { binary.LittleEndian.PutUint32(data[address-list:], word) }
	put(list, 1)
	put(list+20, tuple)
	put(tuple, 2)
	put(tuple+28, value)
	put(value, 3)
	decoder := Build{
		memory: image.New([]image.Segment{{Base: list, Data: data}}, false),
		known:  map[uint32]string{1: "list", 2: "tuple", 3: "bool"},
	}
	steps := decoder.steps(list, "", 0, nil)
	if len(steps) != 3 || steps[2].path != "/elem/t1" || steps[2].word != 3 {
		test.Fatalf("unexpected anchor path or class: %+v", steps)
	}
	encoded, err := json.Marshal(decoder.Arg(list))
	if err != nil {
		test.Fatal(err)
	}
	const want = `{"type":"list","of":{"type":"tuple","of":[{"type":"bool"}]}}`
	if string(encoded) != want {
		test.Errorf("decoded list = %s, want %s", encoded, want)
	}
}

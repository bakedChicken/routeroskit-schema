package decode

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

type layoutJSON struct {
	Flags map[int]int8 `json:"flags"`
	Ex    map[int]int8 `json:"ex"`
}

//go:embed layouts.json
var layoutsJSON []byte

var layouts []layoutJSON

func init() {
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

func (bitMap *bitmap) tr(rawFlags uint32) uint32 {
	var translatedFlags uint32
	for index := range 32 {
		if rawFlags>>index&1 != 0 && bitMap[index] >= 0 {
			translatedFlags |= 1 << bitMap[index]
		}
	}
	return translatedFlags
}

type layout struct {
	index         int
	flags, ex     bitmap
	signedImplied bool // no separate signed bit: "signed" (0x20000) implies 0x800
}

func makeLayout(layoutIndex int, bigEndian bool) layout {
	layoutSpec := layout{index: layoutIndex}
	for rawBit := range layoutSpec.flags {
		layoutSpec.flags[rawBit], layoutSpec.ex[rawBit] = -1, -1
	}
	swap := func(bitIndex int) int {
		if bigEndian {
			return (3-bitIndex/8)*8 + bitIndex%8
		}
		return bitIndex
	}
	fill := func(dst *bitmap, src map[int]int8) {
		for rawBit, mappedBit := range src {
			dst[swap(rawBit)] = mappedBit
		}
	}
	fill(&layoutSpec.flags, layouts[layoutIndex].Flags)
	fill(&layoutSpec.ex, layouts[layoutIndex].Ex)
	layoutSpec.signedImplied = true
	for _, mappedBit := range layouts[layoutIndex].Ex {
		if mappedBit == 11 {
			layoutSpec.signedImplied = false
		}
	}
	return layoutSpec
}

func (decoder *Build) slots(recordAddr uint32) (fl, pos uint32, sl map[uint32]uint32) {
	fl = decoder.lay.flags.tr(decoder.memory.W(recordAddr + 4))
	pos = recordAddr + 20
	if fl&flagLongHeader != 0 {
		pos = recordAddr + 24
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

func (decoder *Build) ex(recordAddr uint32) uint32 {
	flags := decoder.lay.ex.tr(decoder.memory.W(recordAddr + 8))
	if decoder.lay.flags.tr(decoder.memory.W(recordAddr+4))&flagFullRange != 0 {
		flags |= boundsFull32
	}
	if decoder.lay.signedImplied && flags&boundsSigned != 0 {
		flags |= boundsHaveSignedLimits
	}
	return flags
}

// selectFlagLayout decodes every int and matcher argument under each layout and keeps the one with the fewest
// impossible results: int bounds with min > max, a matcher without its inner-type slot.
func (decoder *Build) selectFlagLayout(bigEndian bool) error {
	bad := make([]int, len(layouts))
	for layoutIndex := range layouts {
		decoder.lay = makeLayout(layoutIndex, bigEndian)
		for _, rec := range decoder.args {
			switch decoder.kindAt(rec) {
			case "int":
				mn, mx, ok := decoder.intRange(rec)
				if !ok || mn.Cmp(mx) > 0 {
					bad[layoutIndex]++
				}
			case "matcher":
				_, _, sl := decoder.slots(rec)
				matcherSlot, has := sl[slotMatcher]
				if !has || !decoder.memory.In(decoder.memory.W(matcherSlot)) {
					bad[layoutIndex]++
				}
			}
		}
	}
	best := 0
	for layoutIndex := range bad {
		if bad[layoutIndex] < bad[best] {
			best = layoutIndex
		}
	}
	for layoutIndex := range bad {
		if layoutIndex != best && bad[layoutIndex] == bad[best] {
			return fmt.Errorf("flag layouts %d and %d fit equally (%d impossible values each)", best, layoutIndex, bad[best])
		}
	}
	decoder.lay = makeLayout(best, bigEndian)
	return nil
}

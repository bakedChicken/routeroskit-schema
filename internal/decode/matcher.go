package decode

// matcherInner finds a matcher's inner type: the named record that the matcher's slot points just past.
func (decoder *Build) matcherInner(recordAddr uint32) (uint32, bool) {
	_, _, sl := decoder.slots(recordAddr)
	pointerAddr, has := sl[slotMatcher]
	if !has {
		return 0, false
	}
	ip := decoder.memory.W(pointerAddr)
	if ip == 0 || !decoder.memory.In(ip) {
		return 0, false
	}
	for wordOffset := uint32(3); wordOffset < 40; wordOffset++ {
		innerRecord := ip - 4*wordOffset
		if decoder.kindAt(innerRecord) == "" {
			continue
		}
		if _, ok := decoder.text(decoder.memory.W(innerRecord + 12)); ok {
			return innerRecord, true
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

func (decoder *Build) matcherParts(recordAddr uint32) []matcherPart {
	base, size := decoder.memory.W(recordAddr+16), decoder.memory.W(recordAddr+20)
	seg := decoder.memory.Seg(base)
	if seg == nil || size == 0 || uint64(base)+uint64(size) > seg.End() || uint64(base)+uint64(size) >= 1<<32 {
		return nil
	}
	var out []matcherPart
	for _, stride := range []uint32{52, 48} {
		if size%stride != 0 || size/stride > 64 {
			continue
		}
		if parts := decoder.matcherRows(recordAddr, base, size, stride); parts != nil {
			if out != nil {
				return nil // two layouts passed; don't guess
			}
			out = parts
		}
	}
	return out
}

// A matcher row describes one part of a command-line expression. Firmware
// layouts place its argument pointer in either of the two trailing words.
type matcherRow struct {
	syntaxAddress uint32
	mode          uint32
	firstRecord   uint32
	secondRecord  uint32
}

func (decoder *Build) readMatcherRow(address, size uint32) matcherRow {
	return matcherRow{
		syntaxAddress: decoder.memory.W(address),
		mode:          decoder.memory.W(address + 4),
		firstRecord:   decoder.memory.W(address + size - 8),
		secondRecord:  decoder.memory.W(address + size - 4),
	}
}

func (decoder *Build) matcherRows(recordAddr, base, size, stride uint32) []matcherPart {
	parts := make([]matcherPart, 0, size/stride)
	for pos := base; pos < base+size; pos += stride {
		row := decoder.readMatcherRow(pos, stride)
		head := row.syntaxAddress
		first, second := row.firstRecord, row.secondRecord
		inFirst, inSecond := decoder.memory.In(first), decoder.memory.In(second)
		if first == 0 && second == 0 && head != 0 {
			// A fixed keyword (e.g. the old routing-filter "jump")
			// needs no type record and is stored in the syntax string.
			literal, ok := decoder.memory.Name(head)
			if !ok {
				// Early routing filters put the adjacent delimiter
				// in the keyword row ("select>" or "chain>").
				keyword, named := decoder.memory.Name(decoder.memory.W(recordAddr + 12))
				literal, ok = decoder.text(head)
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
		if rec&3 != 0 || decoder.memory.Seg(rec) != decoder.memory.Seg(rec+12) || decoder.memory.W(rec) == 0 {
			return nil
		}
		part := matcherPart{rec: rec}
		if head < rec && rec-head <= 4 && decoder.memory.Seg(head) == decoder.memory.Seg(rec) {
			// Inline syntax is bytes, not a native-endian word. Don't include
			// padding before the start of an unaligned token.
			syntax, ok := decoder.memory.LE32(rec - 4)
			if !ok {
				return nil
			}
			part.syntax = syntax >> ((4 - (rec - head)) * 8)
			if part.syntax >= 0x20 && part.syntax <= 0x7e {
				part.prefix, part.syntax = string(rune(part.syntax)), 0
			}
		} else if str, ok := decoder.text(head); ok {
			part.prefix = str
		} else if syntaxWord, ok := decoder.memory.LE32(head); !ok || syntaxWord&0xff != 0 {
			return nil
		}
		name, named := decoder.memory.Name(decoder.memory.W(rec + 12))
		part.name = name
		if inSecond && (!named || row.mode == 2) && (part.prefix == "!" || part.syntax == '!'<<8) {
			part.literal, part.optional = "!", true
		} else if inSecond && (part.prefix == "-" || part.prefix == "+") && row.mode == 2 {
			part.literal, part.optional = part.prefix, true
		} else if !named {
			return nil
		}
		parts = append(parts, part)
	}
	return parts
}

func (decoder *Build) resolveMatcher(recordAddr uint32, depth int) *Type {
	if parts := decoder.matcherParts(recordAddr); len(parts) != 0 {
		if len(parts) == 2 && parts[0].literal == "!" && parts[1].literal == "" && parts[1].prefix == "" && parts[1].syntax == 0 {
			return &Type{Type: "negatable", Element: decoder.resolve(parts[1].rec, depth+1)}
		}
		of := make([]*Type, 0, len(parts))
		for index := 0; index < len(parts); {
			part := parts[index]
			if part.literal != "" && !part.optional {
				of = append(of, &Type{Type: "literal", Literal: part.literal})
				index++
				continue
			}
			if part.literal != "" {
				var tokens []*Type
				for index < len(parts) && parts[index].literal != "" && parts[index].optional {
					tokens = append(tokens, &Type{Type: "literal", Literal: parts[index].literal})
					index++
				}
				of = append(of, &Type{Type: "optional", Element: unionOrOne(tokens)})
				continue
			}
			argumentType := decoder.resolve(part.rec, depth+1)
			argumentType.Name = part.name
			argumentType.Prefix = part.prefix
			argumentType.SyntaxWord = part.syntax
			of = append(of, argumentType)
			index++
		}
		return &Type{Type: "pattern", Members: of}
	}
	if innerRecord, ok := decoder.matcherInner(recordAddr); ok {
		return &Type{Type: "negatable", Element: decoder.resolve(innerRecord, depth+1)}
	}
	return &Type{Type: "unknown", Class: "matcher"}
}

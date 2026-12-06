// Package menu reads the console menu tree: menus, their commands, the
// commands' arguments and each menu's property table.
//
// A menu or command record: +12 name, +16/+20 array of children (pointer,
// length in bytes), +24 parent. A command's argument array is at +16 or +24.
package menu

import (
	"sort"

	"github.com/bakedChicken/routeros-schema/internal/image"
)

type Command struct {
	Args map[string]uint32 // argument name -> argument record
}

type Menu struct {
	Path       string
	Commands   map[string]*Command
	Properties map[string]uint16 // property name -> flags from the menu's property table
}

type Tree struct {
	Menus map[string]*Menu
}

type reader struct {
	m *image.Image
}

func (r reader) name(rec uint32) (string, bool) {
	p, ok := r.m.U32(rec + 12)
	if !ok || !r.m.In(p) {
		return "", false
	}
	return r.m.Name(p)
}

// array reads ln/4 pointers at p; all must point into the image.
func (r reader) array(p uint32, pOK bool, ln uint32, lnOK bool) ([]uint32, bool) {
	if !pOK || !lnOK || !r.m.In(p) || ln == 0 || ln%4 != 0 || ln > 16384 {
		return nil, false
	}
	out := make([]uint32, ln/4)
	for k := range out {
		v, ok := r.m.U32(p + 4*uint32(k))
		if !ok || !r.m.In(v) {
			return nil, false
		}
		out[k] = v
	}
	return out, true
}

func (r reader) arrayAt(rec, off uint32) ([]uint32, bool) {
	p, pOK := r.m.U32(rec + off)
	ln, lnOK := r.m.U32(rec + off + 4)
	return r.array(p, pOK, ln, lnOK)
}

func (r reader) isDir(rec, parent uint32) bool {
	if v, ok := r.m.U32(rec + 24); !ok || v != parent {
		return false
	}
	_, ok := r.arrayAt(rec, 16)
	return ok
}

// args lists a command's arguments. A command whose +16 points at another named record (not an array) takes that record's arguments.
func (r reader) args(c uint32, depth int, out map[string]uint32) {
	t, tOK := r.m.U32(c + 16)
	if depth < 3 && tOK && r.m.In(t) {
		if _, named := r.name(t); named {
			ln, lnOK := r.m.U32(c + 20)
			if _, isArr := r.array(t, true, ln, lnOK); !isArr {
				r.args(t, depth+1, out)
				return
			}
		}
	}
	for _, po := range []uint32{16, 24} {
		arr, ok := r.arrayAt(c, po)
		if !ok {
			continue
		}
		for _, x := range arr {
			if n, ok := r.name(x); ok {
				out[n] = x
			}
		}
	}
}

// props finds the property table: an array of (name record, flags) pairs at one of the record's words 7..47, with at least one flags value having 0x8.
func (r reader) props(rec uint32) map[string]uint16 {
	for i := uint32(7); i < 48; i++ {
		p, pOK := r.m.U32(rec + 4*i)
		ln, lnOK := r.m.U32(rec + 4*i + 4)
		if !pOK || !lnOK || !r.m.In(p) || ln == 0 || ln%8 != 0 || ln > 8*2048 {
			continue
		}
		out := map[string]uint16{}
		good, any8 := true, false
		for k := uint32(0); k < ln/8; k++ {
			e, eOK := r.m.U32(p + 8*k)
			f, fOK := r.m.U32(p + 8*k + 4)
			if !eOK || !r.m.In(e) || !fOK || f > 0xffff {
				good = false
				break
			}
			n, ok := r.name(e)
			if !ok {
				good = false
				break
			}
			out[n] |= uint16(f)
			any8 = any8 || f&0x8 != 0
		}
		if good && any8 {
			return out
		}
	}
	return nil
}

func (r reader) walk(t *Tree, rec uint32, path string, seen map[uint32]bool) {
	if seen[rec] {
		return
	}
	seen[rec] = true
	key := path
	if key == "" {
		key = "/"
	}
	node := t.Menus[key]
	if node == nil {
		node = &Menu{Path: key, Commands: map[string]*Command{}}
		t.Menus[key] = node
	}
	if p := r.props(rec); p != nil {
		node.Properties = p
	}
	kids, _ := r.arrayAt(rec, 16)
	for _, c := range kids {
		n, ok := r.name(c)
		if !ok {
			continue
		}
		if r.isDir(c, rec) {
			delete(node.Commands, n)
			r.walk(t, c, path+"/"+n, seen)
			continue
		}
		cmd := node.Commands[n]
		if cmd == nil {
			cmd = &Command{Args: map[string]uint32{}}
			node.Commands[n] = cmd
		}
		r.args(c, 0, cmd.Args)
	}
}

// Read finds the root menus (records with no parent whose children point back to them) and walks them.
func Read(m *image.Image) *Tree {
	r := reader{m}
	t := &Tree{Menus: map[string]*Menu{}}
	var roots []uint32
	for _, s := range m.Segs {
		for o := 0; o < len(s.Data)-28; o += 4 {
			rec := s.Base + uint32(o)
			if m.Order.Uint32(s.Data[o+24:]) != 0 {
				continue
			}
			if _, ok := r.name(rec); !ok {
				continue
			}
			if _, ok := r.arrayAt(rec, 16); !ok {
				continue
			}
			roots = append(roots, rec)
		}
	}
	seen := map[uint32]bool{}
	for _, rec := range roots {
		kids, _ := r.arrayAt(rec, 16)
		for _, k := range kids {
			if v, ok := m.U32(k + 24); ok && v == rec {
				r.walk(t, rec, "", seen)
				break
			}
		}
	}
	return t
}

// Paths returns the menu paths in order.
func (t *Tree) Paths() []string {
	out := make([]string, 0, len(t.Menus))
	for p := range t.Menus {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

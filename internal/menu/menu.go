// Package menu reads the console menu tree: menus, their commands, the
// commands' arguments and each menu's property table.
//
// A menu or command record: +12 name, +16/+20 array of children (pointer,
// length in bytes), +24 parent. A command's argument array is at +16 or +24.
package menu

import (
	"slices"
	"sort"

	"github.com/bakedChicken/routeros-schema/internal/image"
)

// Menu and command records share a header. A command can refer to another
// command through the same field that usually holds its argument array.
const (
	recordNameOffset         = 12
	childrenOffset           = 16
	childrenLengthOffset     = 20
	parentOffset             = 24
	alternateArgumentsOffset = 24
	menuHeaderSize           = 28
)

// Command describes one command in a RouterOS console menu.
type Command struct {
	Args map[string]uint32 // argument name -> argument record
}

// Menu describes a node of the RouterOS console tree.
type Menu struct {
	Path       string
	Commands   map[string]*Command
	Properties map[string]uint16 // property name -> flags from the menu's property table
}

// Tree holds the menus discovered in the firmware image.
type Tree struct {
	Menus map[string]*Menu
}

type reader struct {
	memory *image.Image
}

func (menuReader reader) name(rec uint32) (string, bool) {
	nameAddr, ok := menuReader.memory.U32(rec + recordNameOffset)
	if !ok || !menuReader.memory.In(nameAddr) {
		return "", false
	}
	return menuReader.memory.Name(nameAddr)
}

// array reads ln/4 pointers at p; all must point into the image.
func (menuReader reader) array(arrayAddr uint32, pOK bool, ln uint32, lnOK bool) ([]uint32, bool) {
	if !pOK || !lnOK || !menuReader.memory.In(arrayAddr) || ln == 0 || ln%4 != 0 || ln > 16384 {
		return nil, false
	}
	out := make([]uint32, ln/4)
	for entryIndex := range out {
		targetAddr, ok := menuReader.memory.U32(arrayAddr + 4*uint32(entryIndex))
		if !ok || !menuReader.memory.In(targetAddr) {
			return nil, false
		}
		out[entryIndex] = targetAddr
	}
	return out, true
}

func (menuReader reader) arrayAt(rec, off uint32) ([]uint32, bool) {
	arrayAddr, pOK := menuReader.memory.U32(rec + off)
	ln, lnOK := menuReader.memory.U32(rec + off + 4)
	return menuReader.array(arrayAddr, pOK, ln, lnOK)
}

func (menuReader reader) isDir(rec, parent uint32) bool {
	if targetAddr, ok := menuReader.memory.U32(rec + parentOffset); !ok || targetAddr != parent {
		return false
	}
	_, ok := menuReader.arrayAt(rec, childrenOffset)
	return ok
}

// menuAlias reports whether rec points to an existing menu, not a command's argument list.
func (menuReader reader) menuAlias(rec uint32, name string) bool {
	target := menuReader.memory.W(rec + childrenOffset)
	targetName, ok := menuReader.name(target)
	if !ok || targetName != name {
		return false
	}
	parent := menuReader.memory.W(target + parentOffset)
	if parent == 0 || !menuReader.isDir(target, parent) {
		return false
	}
	siblings, _ := menuReader.arrayAt(parent, childrenOffset)
	return slices.Contains(siblings, target)
}

// args lists a command's arguments. A command whose +16 points at another named record (not an array) takes that record's arguments.
func (menuReader reader) args(commandAddr uint32, depth int, out map[string]uint32) {
	targetAddr, tOK := menuReader.memory.U32(commandAddr + childrenOffset)
	if depth < 3 && tOK && menuReader.memory.In(targetAddr) {
		if _, named := menuReader.name(targetAddr); named {
			ln, lnOK := menuReader.memory.U32(commandAddr + childrenLengthOffset)
			if _, isArr := menuReader.array(targetAddr, true, ln, lnOK); !isArr {
				menuReader.args(targetAddr, depth+1, out)
				return
			}
		}
	}
	for _, po := range []uint32{childrenOffset, alternateArgumentsOffset} {
		arr, ok := menuReader.arrayAt(commandAddr, po)
		if !ok {
			continue
		}
		for _, argumentAddr := range arr {
			if name, ok := menuReader.name(argumentAddr); ok {
				out[name] = argumentAddr
			}
		}
	}
}

// props takes the first candidate in words 7..47 with valid (name, flags)
// pairs and bit 0x8 set on at least one entry. This heuristic can select
// another menu's table. On 7.25 i386 it finds LED settings for /system/identity.
func (menuReader reader) props(rec uint32) map[string]uint16 {
	for index := uint32(7); index < 48; index++ {
		arrayAddr, pOK := menuReader.memory.U32(rec + 4*index)
		ln, lnOK := menuReader.memory.U32(rec + 4*index + 4)
		if !pOK || !lnOK || !menuReader.memory.In(arrayAddr) || ln == 0 || ln%8 != 0 || ln > 8*2048 {
			continue
		}
		out := map[string]uint16{}
		good, any8 := true, false
		for entryIndex := range ln / 8 {
			nameRecord, eOK := menuReader.memory.U32(arrayAddr + 8*entryIndex)
			flags, fOK := menuReader.memory.U32(arrayAddr + 8*entryIndex + 4)
			if !eOK || !menuReader.memory.In(nameRecord) || !fOK || flags > 0xffff {
				good = false
				break
			}
			name, ok := menuReader.name(nameRecord)
			if !ok {
				good = false
				break
			}
			out[name] |= uint16(flags)
			any8 = any8 || flags&0x8 != 0
		}
		if good && any8 {
			return out
		}
	}
	return nil
}

func (menuReader reader) walk(tree *Tree, rec uint32, path string, seen map[uint32]bool) {
	if seen[rec] {
		return
	}
	seen[rec] = true
	key := path
	if key == "" {
		key = "/"
	}
	node := tree.Menus[key]
	if node == nil {
		node = &Menu{Path: key, Commands: map[string]*Command{}}
		tree.Menus[key] = node
	}
	if properties := menuReader.props(rec); properties != nil {
		node.Properties = properties
	}
	kids, _ := menuReader.arrayAt(rec, childrenOffset)
	for _, childAddr := range kids {
		name, ok := menuReader.name(childAddr)
		if !ok {
			continue
		}
		if menuReader.isDir(childAddr, rec) {
			delete(node.Commands, name)
			menuReader.walk(tree, childAddr, path+"/"+name, seen)
			continue
		}
		if menuReader.menuAlias(childAddr, name) {
			continue
		}
		cmd := node.Commands[name]
		if cmd == nil {
			cmd = &Command{Args: map[string]uint32{}}
			node.Commands[name] = cmd
		}
		menuReader.args(childAddr, 0, cmd.Args)
	}
}

// Read finds the root menus (records with no parent whose children point back to them) and walks them.
func Read(memory *image.Image) *Tree {
	menuReader := reader{memory}
	tree := &Tree{Menus: map[string]*Menu{}}
	var roots []uint32
	for _, segment := range memory.Segs {
		for offset := 0; offset < len(segment.Data)-menuHeaderSize; offset += 4 {
			rec := segment.Base + uint32(offset)
			if memory.Order.Uint32(segment.Data[offset+parentOffset:]) != 0 {
				continue
			}
			if _, ok := menuReader.name(rec); !ok {
				continue
			}
			if _, ok := menuReader.arrayAt(rec, childrenOffset); !ok {
				continue
			}
			roots = append(roots, rec)
		}
	}
	seen := map[uint32]bool{}
	for _, rec := range roots {
		kids, _ := menuReader.arrayAt(rec, childrenOffset)
		for _, childAddr := range kids {
			if parentAddr, ok := memory.U32(childAddr + parentOffset); ok && parentAddr == rec {
				menuReader.walk(tree, rec, "", seen)
				break
			}
		}
	}
	return tree
}

// Paths returns the menu paths in order.
func (tree *Tree) Paths() []string {
	out := make([]string, 0, len(tree.Menus))
	for menuPath := range tree.Menus {
		out = append(out, menuPath)
	}
	sort.Strings(out)
	return out
}

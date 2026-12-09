// Package schema builds one build's schema from its packages.
package schema

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/bakedChicken/routeros-schema/internal/decode"
	"github.com/bakedChicken/routeros-schema/internal/image"
	"github.com/bakedChicken/routeros-schema/internal/menu"
	"github.com/bakedChicken/routeros-schema/internal/npk"
)

// Menu is the extracted schema of one RouterOS console menu.
type Menu struct {
	Properties map[string]uint16                  `json:"properties,omitempty"` // flags from the menu's property table, undecoded
	Commands   map[string]map[string]*decode.Type `json:"commands"`
}

// Schema describes the commands and arguments in one firmware build.
type Schema struct {
	Version  string           `json:"version"`
	Arch     string           `json:"arch"`
	Built    time.Time        `json:"built"`
	Packages []string         `json:"packages"`
	Menus    map[string]*Menu `json:"menus"`
}

// Architectures whose words are big-endian.
var bigEndian = map[string]bool{"mips": true, "powerpc": true, "smips": true}

var littleEndian = map[string]bool{"i386": true, "arm": true, "arm64": true, "mmips": true, "tile": true}

// Build makes the schema of one build from its packages (same version and architecture).
func Build(pkgs []*npk.Package) (*Schema, error) {
	if len(pkgs) == 0 {
		return nil, errors.New("no packages")
	}
	p0 := pkgs[0]
	if !bigEndian[p0.Arch] && !littleEndian[p0.Arch] {
		return nil, fmt.Errorf("%s %s: unknown architecture", p0.Name, p0.Arch)
	}
	result := &Schema{Version: p0.Version.String(), Arch: p0.Arch, Built: p0.Built, Menus: map[string]*Menu{}}
	var segs []image.Segment
	for _, pkg := range pkgs {
		if pkg.Version != p0.Version || pkg.Arch != p0.Arch {
			return nil, fmt.Errorf("%s %s %s does not match %s %s %s", pkg.Name, pkg.Version, pkg.Arch, p0.Name, p0.Version, p0.Arch)
		}
		result.Packages = append(result.Packages, pkg.Name)
		if pkg.Built.After(result.Built) {
			result.Built = pkg.Built
		}
		for _, memFile := range pkg.Mem {
			segs = append(segs, image.Segment{Base: memFile.Base, Data: memFile.Data})
		}
	}
	sort.Strings(result.Packages)
	memory := image.New(segs, bigEndian[p0.Arch])
	tree := menu.Read(memory)
	args := map[string]uint32{}
	for _, path := range tree.Paths() {
		for cmd, command := range tree.Menus[path].Commands {
			for arg, rec := range command.Args {
				args[path+" "+cmd+" "+arg] = rec
			}
		}
	}
	decoder, _, err := decode.New(memory, p0.Version, args, bigEndian[p0.Arch])
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", result.Version, result.Arch, err)
	}
	for _, path := range tree.Paths() {
		tm := tree.Menus[path]
		out := &Menu{Properties: tm.Properties, Commands: map[string]map[string]*decode.Type{}}
		for cmd, command := range tm.Commands {
			oc := map[string]*decode.Type{}
			for arg, rec := range command.Args {
				oc[arg] = decoder.Arg(rec)
			}
			out.Commands[cmd] = oc
		}
		result.Menus[path] = out
	}
	return result, nil
}

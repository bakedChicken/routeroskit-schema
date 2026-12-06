// Package schema builds one build's schema from its packages.
package schema

import (
	"fmt"
	"sort"
	"time"

	"github.com/bakedChicken/routeros-schema/internal/decode"
	"github.com/bakedChicken/routeros-schema/internal/image"
	"github.com/bakedChicken/routeros-schema/internal/menu"
	"github.com/bakedChicken/routeros-schema/internal/npk"
)

type Menu struct {
	Properties map[string]uint16                  `json:"properties,omitempty"` // flags from the menu's property table, undecoded
	Commands   map[string]map[string]*decode.Type `json:"commands"`
}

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
		return nil, fmt.Errorf("no packages")
	}
	p0 := pkgs[0]
	if !bigEndian[p0.Arch] && !littleEndian[p0.Arch] {
		return nil, fmt.Errorf("%s %s: unknown architecture", p0.Name, p0.Arch)
	}
	s := &Schema{Version: p0.Version.String(), Arch: p0.Arch, Built: p0.Built, Menus: map[string]*Menu{}}
	var segs []image.Segment
	for _, p := range pkgs {
		if p.Version != p0.Version || p.Arch != p0.Arch {
			return nil, fmt.Errorf("%s %s %s does not match %s %s %s", p.Name, p.Version, p.Arch, p0.Name, p0.Version, p0.Arch)
		}
		s.Packages = append(s.Packages, p.Name)
		if p.Built.After(s.Built) {
			s.Built = p.Built
		}
		for _, f := range p.Mem {
			segs = append(segs, image.Segment{Base: f.Base, Data: f.Data})
		}
	}
	sort.Strings(s.Packages)
	m := image.New(segs, bigEndian[p0.Arch])
	tree := menu.Read(m)
	args := map[string]uint32{}
	for _, path := range tree.Paths() {
		for cmd, c := range tree.Menus[path].Commands {
			for arg, rec := range c.Args {
				args[path+" "+cmd+" "+arg] = rec
			}
		}
	}
	b, _, err := decode.New(m, p0.Version, args, bigEndian[p0.Arch])
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", s.Version, s.Arch, err)
	}
	for _, path := range tree.Paths() {
		tm := tree.Menus[path]
		out := &Menu{Properties: tm.Properties, Commands: map[string]map[string]*decode.Type{}}
		for cmd, c := range tm.Commands {
			oc := map[string]*decode.Type{}
			for arg, rec := range c.Args {
				oc[arg] = b.Arg(rec)
			}
			out.Commands[cmd] = oc
		}
		s.Menus[path] = out
	}
	return s, nil
}

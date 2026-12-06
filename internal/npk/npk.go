// Package npk reads a RouterOS package: its header parts and the console
// type files (.mem) inside its squashfs.
package npk

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/CalebQ42/squashfs"
)

const (
	magic        = 0xbad0f11e
	partInfo     = 1  // name[16], version (patch, type, minor, major), build time
	partArch     = 16 // architecture name
	consoleDir   = "nova/lib/console"
	bundleDir    = "bndl"
	squashfsMark = "hsqs"
)

// Version is a RouterOS release as the package header encodes it.
type Version struct {
	Major, Minor, Patch int
	Tag                 string // "", "beta" or "rc"
}

func (v Version) String() string {
	if v.Tag != "" {
		return fmt.Sprintf("%d.%d%s%d", v.Major, v.Minor, v.Tag, v.Patch)
	}
	if v.Patch != 0 {
		return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	}
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// Less orders releases: betas before release candidates before the release, then patch releases.
func (v Version) Less(o Version) bool {
	a, b := v.key(), o.key()
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func (v Version) key() [5]int {
	rank := map[string]int{"beta": 0, "rc": 1, "": 2}[v.Tag]
	if v.Tag != "" {
		return [5]int{v.Major, v.Minor, rank, v.Patch, 0}
	}
	return [5]int{v.Major, v.Minor, rank, 0, v.Patch}
}

// ParseVersion reads "7.1", "7.1.5", "7.20beta2" or "7.1rc5".
func ParseVersion(s string) (Version, error) {
	var v Version
	rest := s
	for _, tag := range []string{"beta", "rc"} {
		if i := strings.Index(s, tag); i > 0 {
			n, err := strconv.Atoi(s[i+len(tag):])
			if err != nil {
				return v, fmt.Errorf("version %q: %w", s, err)
			}
			v.Tag, v.Patch, rest = tag, n, s[:i]
		}
	}
	f := strings.Split(rest, ".")
	if len(f) < 2 || len(f) > 3 || (len(f) == 3 && v.Tag != "") {
		return v, fmt.Errorf("version %q: want major.minor[.patch][betaN|rcN]", s)
	}
	nums := make([]int, len(f))
	for i, x := range f {
		n, err := strconv.Atoi(x)
		if err != nil {
			return v, fmt.Errorf("version %q: %w", s, err)
		}
		nums[i] = n
	}
	v.Major, v.Minor = nums[0], nums[1]
	if len(nums) == 3 {
		v.Patch = nums[2]
	}
	return v, nil
}

// MemFile is one console type file: its bytes are loaded at Base.
type MemFile struct {
	Path string
	Base uint32
	Data []byte
}

// Package is what extract needs from one .npk file.
type Package struct {
	Name    string
	Version Version
	Arch    string
	Built   time.Time
	Mem     []MemFile
}

// Read parses the package header and loads every console .mem file, including bundled packages.
func Read(file string) (*Package, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if len(b) < 8 || binary.LittleEndian.Uint32(b) != magic {
		return nil, fmt.Errorf("%s: not a RouterOS package", file)
	}
	p := &Package{}
	var fsys []byte
	for o := 8; o+6 <= len(b); {
		typ, n := binary.LittleEndian.Uint16(b[o:]), int(binary.LittleEndian.Uint32(b[o+2:]))
		if o+6+n > len(b) {
			return nil, fmt.Errorf("%s: part %d runs past the end", file, typ)
		}
		d := b[o+6 : o+6+n]
		switch {
		case typ == partInfo && n >= 24 && p.Name == "": // later parts describe bundled packages
			p.Name = string(bytes.TrimRight(d[:16], "\x00"))
			p.Version = Version{Major: int(d[19]), Minor: int(d[18]), Patch: int(d[16])}
			switch d[17] {
			case 'f':
			case 'b':
				p.Version.Tag = "beta"
			case 'c':
				p.Version.Tag = "rc"
			default:
				return nil, fmt.Errorf("%s: unknown release type %#x", file, d[17])
			}
			p.Built = time.Unix(int64(binary.LittleEndian.Uint32(d[20:])), 0).UTC()
		case typ == partArch && p.Arch == "":
			p.Arch = string(bytes.TrimRight(d, "\x00"))
		case bytes.HasPrefix(d, []byte(squashfsMark)) && fsys == nil:
			fsys = d
		}
		o += 6 + n
	}
	if p.Name == "" || p.Arch == "" {
		return nil, fmt.Errorf("%s: package header has no name or architecture", file)
	}
	if fsys == nil {
		return nil, fmt.Errorf("%s: no squashfs part", file)
	}
	r, err := squashfs.NewReader(bytes.NewReader(fsys))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	dirs := []string{consoleDir}
	if bundles, err := r.ReadDir(bundleDir); err == nil {
		for _, e := range bundles {
			dirs = append(dirs, path.Join(bundleDir, e.Name(), consoleDir))
		}
	}
	for _, dir := range dirs {
		ents, err := r.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, dir, err)
		}
		for _, e := range ents {
			name := e.Name()
			if !strings.HasSuffix(name, ".mem") || e.IsDir() {
				continue
			}
			base, err := strconv.ParseUint(strings.TrimSuffix(name, ".mem"), 10, 32)
			if err != nil {
				return nil, fmt.Errorf("%s: %s/%s: name is not a load address", file, dir, name)
			}
			data, err := r.ReadFile(path.Join(dir, name))
			if err != nil {
				return nil, fmt.Errorf("%s: %s/%s: %w", file, dir, name, err)
			}
			p.Mem = append(p.Mem, MemFile{Path: path.Join(dir, name), Base: uint32(base), Data: data})
		}
	}
	if len(p.Mem) == 0 {
		return nil, fmt.Errorf("%s: no console type files", file)
	}
	sort.Slice(p.Mem, func(i, j int) bool { return p.Mem[i].Base < p.Mem[j].Base })
	return p, nil
}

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

func (version Version) String() string {
	if version.Tag != "" {
		return fmt.Sprintf("%d.%d%s%d", version.Major, version.Minor, version.Tag, version.Patch)
	}
	if version.Patch != 0 {
		return fmt.Sprintf("%d.%d.%d", version.Major, version.Minor, version.Patch)
	}
	return fmt.Sprintf("%d.%d", version.Major, version.Minor)
}

// Less orders releases: betas before release candidates before the release, then patch releases.
func (version Version) Less(other Version) bool {
	versionKey, otherKey := version.key(), other.key()
	for index := range versionKey {
		if versionKey[index] != otherKey[index] {
			return versionKey[index] < otherKey[index]
		}
	}
	return false
}

func (version Version) key() [5]int {
	rank := map[string]int{"beta": 0, "rc": 1, "": 2}[version.Tag]
	if version.Tag != "" {
		return [5]int{version.Major, version.Minor, rank, version.Patch, 0}
	}
	return [5]int{version.Major, version.Minor, rank, 0, version.Patch}
}

// ParseVersion reads "7.1", "7.1.5", "7.20beta2" or "7.1rc5".
func ParseVersion(text string) (Version, error) {
	var version Version
	rest := text
	for _, tag := range []string{"beta", "rc"} {
		if index := strings.Index(text, tag); index > 0 {
			number, err := strconv.Atoi(text[index+len(tag):])
			if err != nil {
				return version, fmt.Errorf("version %q: %w", text, err)
			}
			version.Tag, version.Patch, rest = tag, number, text[:index]
		}
	}
	components := strings.Split(rest, ".")
	if len(components) < 2 || len(components) > 3 || (len(components) == 3 && version.Tag != "") {
		return version, fmt.Errorf("version %q: want major.minor[.patch][betaN|rcN]", text)
	}
	nums := make([]int, len(components))
	for index, component := range components {
		number, err := strconv.Atoi(component)
		if err != nil {
			return version, fmt.Errorf("version %q: %w", text, err)
		}
		nums[index] = number
	}
	version.Major, version.Minor = nums[0], nums[1]
	if len(nums) == 3 {
		version.Patch = nums[2]
	}
	return version, nil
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

// ErrNoConsole marks a valid NPK that has no console definitions.
var ErrNoConsole = errors.New("no console type files")

// Read parses the package header and loads every console .mem file, including bundled packages.
func Read(file string) (*Package, error) {
	packageBytes, err := os.ReadFile(file) // #nosec G304 -- The caller explicitly selects the local package to extract.
	if err != nil {
		return nil, err
	}
	return Parse(file, packageBytes)
}

// Parse reads the package header and console definitions from NPK bytes.
func Parse(file string, packageBytes []byte) (*Package, error) {
	if len(packageBytes) < 8 || binary.LittleEndian.Uint32(packageBytes) != magic {
		return nil, fmt.Errorf("%s: not a RouterOS package", file)
	}
	pkg := &Package{}
	var fsys []byte
	for offset := 8; offset+6 <= len(packageBytes); {
		typ, partSize := binary.LittleEndian.Uint16(packageBytes[offset:]), int(binary.LittleEndian.Uint32(packageBytes[offset+2:]))
		if offset+6+partSize > len(packageBytes) {
			return nil, fmt.Errorf("%s: part %d runs past the end", file, typ)
		}
		payload := packageBytes[offset+6 : offset+6+partSize]
		switch {
		case typ == partInfo && partSize >= 24 && pkg.Name == "": // later parts describe bundled packages
			pkg.Name = string(bytes.TrimRight(payload[:16], "\x00"))
			pkg.Version = Version{Major: int(payload[19]), Minor: int(payload[18]), Patch: int(payload[16])}
			switch payload[17] {
			case 'f':
			case 'b':
				pkg.Version.Tag = "beta"
			case 'c':
				pkg.Version.Tag = "rc"
			default:
				return nil, fmt.Errorf("%s: unknown release type %#x", file, payload[17])
			}
			pkg.Built = time.Unix(int64(binary.LittleEndian.Uint32(payload[20:])), 0).UTC()
		case typ == partArch && pkg.Arch == "":
			pkg.Arch = string(bytes.TrimRight(payload, "\x00"))
		case bytes.HasPrefix(payload, []byte(squashfsMark)) && fsys == nil:
			fsys = payload
		}
		offset += 6 + partSize
	}
	if pkg.Name == "" || pkg.Arch == "" {
		return nil, fmt.Errorf("%s: package header has no name or architecture", file)
	}
	if fsys == nil {
		return nil, fmt.Errorf("%s: no squashfs part", file)
	}
	filesystem, err := squashfs.NewReader(bytes.NewReader(fsys))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	dirs := []string{consoleDir}
	if bundles, err := filesystem.ReadDir(bundleDir); err == nil {
		for _, entry := range bundles {
			dirs = append(dirs, path.Join(bundleDir, entry.Name(), consoleDir))
		}
	}
	for _, dir := range dirs {
		ents, err := filesystem.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, dir, err)
		}
		for _, entry := range ents {
			name := entry.Name()
			if !strings.HasSuffix(name, ".mem") || entry.IsDir() {
				continue
			}
			base, err := strconv.ParseUint(strings.TrimSuffix(name, ".mem"), 10, 32)
			if err != nil {
				return nil, fmt.Errorf("%s: %s/%s: name is not a load address", file, dir, name)
			}
			data, err := filesystem.ReadFile(path.Join(dir, name))
			if err != nil {
				return nil, fmt.Errorf("%s: %s/%s: %w", file, dir, name, err)
			}
			pkg.Mem = append(pkg.Mem, MemFile{Path: path.Join(dir, name), Base: uint32(base), Data: data})
		}
	}
	if len(pkg.Mem) == 0 {
		return nil, fmt.Errorf("%s: %w", file, ErrNoConsole)
	}
	sort.Slice(pkg.Mem, func(index, rightIndex int) bool { return pkg.Mem[index].Base < pkg.Mem[rightIndex].Base })
	return pkg, nil
}

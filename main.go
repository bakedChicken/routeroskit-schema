// routeros-schema reads the RouterOS command schema out of the firmware packages.
//
//	routeros-schema fetch [-o dir] version [arch...]   download routeros-<version>[-<arch>].npk
//	routeros-schema extract [-o dir] package.npk...     write <dir>/<version>-<arch>.json per build
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/bakedChicken/routeros-schema/internal/npk"
	"github.com/bakedChicken/routeros-schema/internal/schema"
)

const downloads = "https://download.mikrotik.com/routeros"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "fetch":
		err = fetch(os.Args[2:])
	case "extract":
		err = extract(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "routeros-schema:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: routeros-schema fetch [-o dir] version [arch...]\n       routeros-schema extract [-o dir] package.npk...")
	os.Exit(2)
}

// fetch downloads the main package of a release; arch is a download name (x86, arm, arm64, mipsbe, mmips, ppc, smips, tile).
func fetch(argv []string) error {
	fs := flag.NewFlagSet("fetch", flag.ExitOnError)
	dir := fs.String("o", ".", "output directory")
	fs.Parse(argv)
	if fs.NArg() < 1 {
		usage()
	}
	v := fs.Arg(0)
	if _, err := npk.ParseVersion(v); err != nil {
		return err
	}
	arches := fs.Args()[1:]
	if len(arches) == 0 {
		arches = []string{"x86"}
	}
	for _, a := range arches {
		name := "routeros-" + v + ".npk"
		if a != "x86" {
			name = "routeros-" + v + "-" + a + ".npk"
		}
		if err := download(downloads+"/"+v+"/"+name, filepath.Join(*dir, name)); err != nil {
			return err
		}
		fmt.Println(filepath.Join(*dir, name))
	}
	return nil
}

func download(url, dst string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// extract groups the packages by build (version and architecture) and writes one schema per build.
func extract(argv []string) error {
	fs := flag.NewFlagSet("extract", flag.ExitOnError)
	dir := fs.String("o", ".", "output directory")
	fs.Parse(argv)
	if fs.NArg() < 1 {
		usage()
	}
	builds := map[string][]*npk.Package{}
	for _, f := range fs.Args() {
		p, err := npk.Read(f)
		if err != nil {
			return err
		}
		key := p.Version.String() + "-" + p.Arch
		builds[key] = append(builds[key], p)
	}
	keys := make([]string, 0, len(builds))
	for k := range builds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s, err := schema.Build(builds[k])
		if err != nil {
			return err
		}
		out := filepath.Join(*dir, k+".json")
		b, err := json.MarshalIndent(s, "", " ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Println(out)
	}
	return nil
}

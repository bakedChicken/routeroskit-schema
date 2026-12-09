package cmd

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bakedChicken/routeros-schema/internal/npk"
	"github.com/bakedChicken/routeros-schema/internal/schema"
	"github.com/spf13/cobra"
)

// NewExtractCommand returns the local firmware schema extraction command.
func NewExtractCommand() *cobra.Command {
	var schemaDir string
	extractCmd := &cobra.Command{
		Use:   "extract package.npk [package.npk or extras.zip ...]",
		Short: "Write a JSON schema from one or more local firmware packages",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return extract(schemaDir, args)
		},
	}
	extractCmd.Flags().StringVarP(&schemaDir, "output", "o", ".", "directory for generated schemas")
	return extractCmd
}

// extract groups the packages by build (version and architecture) and writes one schema per build.
func extract(dir string, inputs []string) error {
	builds := map[string][]*npk.Package{}
	for _, packagePath := range inputs {
		packages, err := readInput(packagePath)
		if err != nil {
			return err
		}
		for _, pkg := range packages {
			key := pkg.Version.String() + "-" + pkg.Arch
			builds[key] = append(builds[key], pkg)
		}
	}
	if len(builds) == 0 {
		return npk.ErrNoConsole
	}
	keys := make([]string, 0, len(builds))
	for buildKey := range builds {
		keys = append(keys, buildKey)
	}
	sort.Strings(keys)
	for _, buildKey := range keys {
		if err := writeSchema(dir, builds[buildKey]); err != nil {
			return err
		}
	}
	return nil
}

func readInput(file string) ([]*npk.Package, error) {
	if strings.HasSuffix(strings.ToLower(file), ".zip") {
		return readExtraPackages(file)
	}
	pkg, err := npk.Read(file)
	if errors.Is(err, npk.ErrNoConsole) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []*npk.Package{pkg}, nil
}

func writeSchema(dir string, packages []*npk.Package) error {
	seen := map[string]bool{}
	unique := make([]*npk.Package, 0, len(packages))
	for _, pkg := range packages {
		if !seen[pkg.Name] {
			seen[pkg.Name] = true
			unique = append(unique, pkg)
		}
	}
	buildSchema, err := schema.Build(unique)
	if err != nil {
		return err
	}
	out := filepath.Join(dir, buildSchema.Version+"-"+buildSchema.Arch+".json")
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(buildSchema); err != nil {
		return err
	}
	if err := os.WriteFile(out, output.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

func readExtraPackages(file string) (packages []*npk.Package, err error) {
	archive, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	defer func() { err = errors.Join(err, archive.Close()) }()
	npks := 0
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() || !strings.EqualFold(filepath.Ext(entry.Name), ".npk") {
			continue
		}
		npks++
		pkg, err := readZIPPackage(entry)
		if errors.Is(err, npk.ErrNoConsole) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		packages = append(packages, pkg)
	}
	if npks == 0 {
		return nil, fmt.Errorf("%s: extra-package bundle has no NPK files", file)
	}
	return packages, nil
}

func readZIPPackage(entry *zip.File) (*npk.Package, error) {
	const maxPackageBytes = 256 << 20
	if entry.UncompressedSize64 > maxPackageBytes {
		return nil, fmt.Errorf("%s: NPK is larger than %d bytes", entry.Name, maxPackageBytes)
	}
	r, err := entry.Open()
	if err != nil {
		return nil, err
	}
	buf, err := io.ReadAll(io.LimitReader(r, maxPackageBytes+1))
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, fmt.Errorf("%s: %w", entry.Name, err)
	}
	if len(buf) > maxPackageBytes {
		return nil, fmt.Errorf("%s: NPK exceeds size limit", entry.Name)
	}
	return npk.Parse(entry.Name, buf)
}

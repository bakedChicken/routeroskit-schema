// Package cmd implements the routeros-schema CLI commands.
package cmd

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bakedChicken/routeros-schema/internal/npk"
	"github.com/spf13/cobra"
)

const downloads = "https://download.mikrotik.com/routeros"

// NewFetchCommand returns the firmware download command.
func NewFetchCommand() *cobra.Command {
	var downloadDir, catalog string
	var all, withAddons bool
	fetchCmd := &cobra.Command{
		Use:   "fetch [version] [arch...]",
		Short: "Download RouterOS firmware packages",
		RunE: func(cmd *cobra.Command, args []string) error {
			return fetch(cmd.Context(), args, downloadDir, catalog, all, withAddons)
		},
	}
	fetchCmd.Flags().StringVarP(&downloadDir, "output", "o", ".", "directory for downloaded packages")
	fetchCmd.Flags().BoolVar(&all, "all", false, "fetch every version and architecture in the schema catalog")
	fetchCmd.Flags().BoolVar(&withAddons, "withAddons", false, "also download all add-on NPKs")
	fetchCmd.Flags().StringVar(&catalog, "catalog", "schemas", "schema catalog for --all")
	return fetchCmd
}

func download(ctx context.Context, url, dst string) error {
	return get(ctx, url, func(body io.Reader) error { return saveDownload(dst, body) })
}

func get(ctx context.Context, url string, consume func(io.Reader) error) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return &downloadError{URL: url, Status: resp.Status, Code: resp.StatusCode}
	}
	return consume(resp.Body)
}

func saveDownload(dst string, body io.Reader) error {
	outputFile, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.part")
	if err != nil {
		return err
	}
	tmp := outputFile.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := io.Copy(outputFile, body); err != nil {
		return errors.Join(err, outputFile.Close())
	}
	if err := outputFile.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

var downloadArch = map[string]string{
	"i386": "x86", "arm": "arm", "arm64": "arm64", "mips": "mipsbe",
	"mmips": "mmips", "powerpc": "ppc", "smips": "smips", "tile": "tile",
}

type fetchBuild struct {
	version string
	arch    string // package header and schema spelling
}

func (b fetchBuild) baseName() string {
	if b.arch == "i386" {
		return "routeros-" + b.version + ".npk"
	}
	return "routeros-" + b.version + "-" + downloadArch[b.arch] + ".npk"
}

func (b fetchBuild) bundleName() string {
	return "all_packages-" + downloadArch[b.arch] + "-" + b.version + ".zip"
}

func (b fetchBuild) key() string { return b.version + "-" + b.arch }

func catalogBuilds(dir string) ([]fetchBuild, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no build schemas in %s", dir)
	}
	builds := make([]fetchBuild, 0, len(files))
	for _, file := range files {
		version, arch, ok := strings.Cut(strings.TrimSuffix(filepath.Base(file), ".json"), "-")
		if _, err := npk.ParseVersion(version); err != nil || !ok || downloadArch[arch] == "" {
			return nil, fmt.Errorf("invalid schema filename: %s", file)
		}
		builds = append(builds, fetchBuild{version, arch})
	}
	return builds, nil
}

func fetch(ctx context.Context, args []string, dir, catalog string, all, withAddons bool) error {
	builds, expected, err := selectBuilds(all, catalog, args)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jobs := make(chan fetchBuild, len(builds))
	for _, b := range builds {
		jobs <- b
	}
	close(jobs)
	type outcome struct {
		done bool
		err  error
	}
	results := make(chan outcome, len(builds))
	var workers sync.WaitGroup
	for range min(6, len(builds)) {
		workers.Go(func() {
			for b := range jobs {
				if ctx.Err() != nil {
					return
				}
				done, err := b.fetch(ctx, downloads, dir, !expected[b], withAddons)
				if err != nil {
					err = fmt.Errorf("%s: %w", b.key(), err)
					fmt.Fprintln(os.Stderr, err)
				}
				results <- outcome{done, err}
			}
		})
	}
	workers.Wait()
	close(results)
	count, failed := 0, 0
	var firstErr error
	for r := range results {
		switch {
		case r.err != nil:
			failed++
			if firstErr == nil {
				firstErr = r.err
			}
		case r.done:
			count++
		}
	}
	fmt.Fprintf(os.Stderr, "%d of %d candidate builds downloaded or cached; %d failed\n", count, len(builds), failed)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case failed != 0:
		return fmt.Errorf("%d builds failed, first error: %w", failed, firstErr)
	case count == 0:
		return errors.New("no packages found")
	default:
		return nil
	}
}

func selectBuilds(all bool, catalog string, args []string) ([]fetchBuild, map[fetchBuild]bool, error) {
	expected := make(map[fetchBuild]bool)
	versions := make(map[string]bool)
	selected := make(map[string]bool)
	if all {
		if len(args) != 0 {
			return nil, nil, errors.New("fetch -all does not take a version or architecture")
		}
		catalog, err := catalogBuilds(catalog)
		if err != nil {
			return nil, nil, err
		}
		for _, b := range catalog {
			expected[b] = true
			versions[b.version] = true
		}
	} else {
		if len(args) == 0 {
			return nil, nil, errors.New("fetch requires a version, or -all for the whole catalog")
		}
		if _, err := npk.ParseVersion(args[0]); err != nil {
			return nil, nil, err
		}
		versions[args[0]] = true
		for _, name := range args[1:] {
			var matched bool
			for arch, published := range downloadArch {
				if name == arch || name == published {
					selected[arch] = true
					expected[fetchBuild{args[0], arch}] = true
					matched = true
					break
				}
			}
			if !matched {
				return nil, nil, fmt.Errorf("unknown architecture %q", name)
			}
		}
	}
	var builds []fetchBuild
	for version := range versions {
		for arch := range downloadArch {
			if len(selected) == 0 || selected[arch] {
				builds = append(builds, fetchBuild{version, arch})
			}
		}
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].key() < builds[j].key() })
	return builds, expected, nil
}

func (b fetchBuild) fetch(ctx context.Context, root, dir string, probeArch, withAddons bool) (bool, error) {
	base := filepath.Join(dir, b.baseName())
	// The catalog uses the package header architecture in filenames.
	cached := filepath.Join(dir, b.key()+".npk")
	if _, err := os.Stat(cached); err == nil {
		// Reuse the catalog-named base package.
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	} else if err := ensureDownload(ctx, root+"/"+b.version+"/"+b.baseName(), base); err != nil {
		if probeArch && isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !withAddons {
		return true, nil
	}

	url := root + "/" + b.version + "/" + b.bundleName()
	err := get(ctx, url, func(body io.Reader) error {
		const maxBundle = 512 << 20
		data, err := io.ReadAll(io.LimitReader(body, maxBundle+1))
		if err != nil {
			return err
		}
		if len(data) > maxBundle {
			return fmt.Errorf("%s: extra-package bundle exceeds %d bytes", url, maxBundle)
		}
		return unpackNPKs(ctx, dir, data)
	})
	switch {
	case isNotFound(err):
		fmt.Fprintf(os.Stderr, "%s: no published extra-package bundle (HTTP 404)\n", b.key())
	case err != nil:
		return false, err
	}
	return true, nil
}

func unpackNPKs(ctx context.Context, dir string, data []byte) error {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range archive.File {
		if !entry.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name), ".npk") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		dst := filepath.Join(dir, filepath.Base(entry.Name))
		info, err := os.Lstat(dst)
		if err == nil && info.Mode().IsRegular() && uint64(info.Size()) == entry.UncompressedSize64 {
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		r, err := entry.Open()
		if err != nil {
			return err
		}
		writeErr := saveDownload(dst, r)
		if err := errors.Join(writeErr, r.Close()); err != nil {
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
	}
	if count == 0 {
		return errors.New("extra-package bundle has no NPK files")
	}
	return nil
}

type downloadError struct {
	URL, Status string
	Code        int
}

func (e *downloadError) Error() string { return e.URL + ": " + e.Status }

func isNotFound(err error) bool {
	var status *downloadError
	return errors.As(err, &status) && status.Code == http.StatusNotFound
}

func ensureDownload(ctx context.Context, url, dst string) error {
	info, err := os.Stat(dst)
	if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return download(ctx, url, dst)
}

//go:build linux

package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// extractMain is `sandbox-vm extract`: the reaper's way to archive a state
// disk as a tree (plan 2b ruling T7). The image was written by the guest,
// so it is read out with the rescue's bounds (dumpImage); a file over
// --max-file is cut by them, so it is left out and listed in skipped.txt.
// --out must not exist; on any failure it is not made, and the reaper keeps
// the image itself.
func extractMain(args []string) error {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	disk := fs.String("disk", "", "the image")
	out := fs.String("out", "", "where the tree goes (must not exist)")
	maxFile := fs.Int64("max-file", 256<<20, "bytes kept per file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*disk) || !filepath.IsAbs(*out) {
		return errors.New("--disk and --out must be absolute paths")
	}
	if _, err := os.Lstat(*out); err == nil {
		return fmt.Errorf("%s exists", *out)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	tree, cleanup, err := dumpImage(*disk, []string{filepath.Dir(*out)}, *maxFile)
	if err != nil {
		return err
	}
	defer cleanup()
	skipped, err := dropCutFiles(tree, *maxFile)
	if err != nil {
		return err
	}
	if len(skipped) > 0 {
		if err := os.WriteFile(filepath.Join(tree, "skipped.txt"), []byte(strings.Join(skipped, "\n")+"\n"), 0o600); err != nil {
			return err
		}
	}
	return os.Rename(tree, *out)
}

// dropCutFiles removes the files the dump cut at maxFile and returns their
// paths relative to tree.
func dropCutFiles(tree string, maxFile int64) ([]string, error) {
	var cut []string
	err := filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() > maxFile {
			rel, _ := filepath.Rel(tree, p)
			cut = append(cut, rel)
			return os.Remove(p)
		}
		return nil
	})
	return cut, err
}

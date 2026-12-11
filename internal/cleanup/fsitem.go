package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/towertail/sampler/internal/scan"
	"github.com/towertail/sampler/pkg/schema"
)

var (
	// ErrChanged means that the item is not the item of the scan.
	ErrChanged = errors.New("the item changed since the scan")
	// ErrTooBig means that the item is larger than the order allows.
	ErrTooBig = errors.New("the item is larger than the order allows")
)

// sizeSlack is the growth that a folder can have over its signed bytes:
// bytes × 1.5 + 1 GB.
const sizeSlack = 1_000_000_000

// maxFolderBytes is the largest measured size of a folder item.
func maxFolderBytes(signed int64) int64 { return signed + signed/2 + sizeSlack }

var dupSuffix = regexp.MustCompile(`-\d+$`)

// cacheKind is true when the rule of the item makes data that changes
// all the time. The folder mtime of such an item is not checked. The
// item id is "<rec id>/<n>" and the rec id is the rule id, with "-<n>"
// for a second hit.
func cacheKind(goos, itemID string) bool {
	rec, _, ok := strings.Cut(itemID, "/")
	if !ok {
		return false
	}
	for _, id := range []string{rec, dupSuffix.ReplaceAllString(rec, "")} {
		for _, r := range scan.RulesFor(goos).Rules {
			if r.ID == id {
				return r.Kind == schema.KindCache || r.Kind == schema.KindBuildOutput
			}
		}
	}
	return false
}

// changed gives an ErrChanged for one field.
func changed(field string, got, want any) error {
	return fmt.Errorf("%w: %s is %v, the order has %v", ErrChanged, field, got, want)
}

// checkItem compares the item at rel with its fingerprint. A symlink at
// rel or in a folder above it never matches. The item must be on the
// device of the allow root. A file must match size and mtime. A folder
// must match mtime unless cache is true.
func checkItem(root *os.Root, rootDev uint64, rel string, it schema.CleanupItem, cache bool) error {
	if rel != "." {
		parts := strings.Split(rel, "/")
		for i := range parts {
			fi, err := root.Lstat(strings.Join(parts[:i+1], "/"))
			if err != nil {
				return fmt.Errorf("%w: %v", ErrChanged, err)
			}
			if fi.Mode()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%w: %s is a symlink", ErrChanged, strings.Join(parts[:i+1], "/"))
			}
		}
	}
	fi, err := root.Lstat(rel)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrChanged, err)
	}
	kind := ""
	switch {
	case fi.IsDir():
		kind = schema.FingerprintDir
	case fi.Mode().IsRegular():
		kind = schema.FingerprintFile
	default:
		return changed("kind", fi.Mode().Type(), it.FP.Kind)
	}
	if kind != it.FP.Kind {
		return changed("kind", kind, it.FP.Kind)
	}
	dev, ino, ok := fileID(fi)
	if !ok {
		return fmt.Errorf("%w: no device and inode", ErrChanged)
	}
	if dev != rootDev {
		return changed("device (not the device of the allow root)", dev, rootDev)
	}
	if dev != it.FP.Dev {
		return changed("device", dev, it.FP.Dev)
	}
	if ino != it.FP.Ino {
		return changed("inode", ino, it.FP.Ino)
	}
	mtime := fi.ModTime().Unix()
	if kind == schema.FingerprintFile {
		if fi.Size() != it.FP.Size {
			return changed("size", fi.Size(), it.FP.Size)
		}
		if mtime != it.FP.Mtime {
			return changed("mtime", mtime, it.FP.Mtime)
		}
		return nil
	}
	if !cache && mtime != it.FP.Mtime {
		return changed("mtime", mtime, it.FP.Mtime)
	}
	return nil
}

// treeBytes adds the allocated bytes of rel and all below it. It does
// not follow links. It stops with ErrTooBig past limit.
func treeBytes(root *os.Root, rel string, limit int64) (int64, error) {
	return walkBytes(root, rel, limit, func(string, fs.FileInfo) bool { return true })
}

// walkBytes adds the allocated bytes of the entries below rel that keep
// gives true for.
func walkBytes(root *os.Root, rel string, limit int64, keep func(p string, fi fs.FileInfo) bool) (int64, error) {
	var n int64
	err := fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !keep(p, fi) {
			return nil
		}
		if n += allocBytes(fi); n > limit {
			return ErrTooBig
		}
		return nil
	})
	return n, err
}

// globFiles gives the regular files directly in rel whose names match
// glob. Links and folders are left out.
func globFiles(root *os.Root, rel, glob string) ([]fs.FileInfo, error) {
	entries, err := fs.ReadDir(root.FS(), rel)
	if err != nil {
		return nil, err
	}
	var out []fs.FileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if ok, _ := path.Match(glob, e.Name()); !ok {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, fi)
	}
	return out, nil
}

// unusedDays gives the unused_days param of a go_cache_trim item.
func unusedDays(it schema.CleanupItem) int64 {
	if d, ok := it.Params[schema.ParamUnusedDays]; ok {
		return d
	}
	return schema.KnownActions[schema.ActionGoCacheTrim].Defaults[schema.ParamUnusedDays]
}

// measure gives the bytes that deleteItem removes. It stops with
// ErrTooBig past limit.
func measure(root *os.Root, rel string, it schema.CleanupItem, now time.Time, limit int64) (int64, error) {
	switch it.Action {
	case schema.ActionDeleteGlob:
		files, err := globFiles(root, rel, it.Glob)
		if err != nil {
			return 0, err
		}
		var n int64
		for _, fi := range files {
			if n += allocBytes(fi); n > limit {
				return n, ErrTooBig
			}
		}
		return n, nil
	case schema.ActionGoCacheTrim:
		cut := now.Add(-time.Duration(unusedDays(it)) * 24 * time.Hour)
		return walkBytes(root, rel, limit, func(_ string, fi fs.FileInfo) bool {
			return fi.Mode().IsRegular() && fi.ModTime().Before(cut)
		})
	}
	return treeBytes(root, rel, limit)
}

// deleteItem removes the item at rel inside root. delete_tree of the
// allow root itself removes its contents and keeps the folder.
func deleteItem(root *os.Root, rel string, it schema.CleanupItem, now time.Time) error {
	switch it.Action {
	case schema.ActionDeleteTree:
		if it.FP.Kind == schema.FingerprintFile {
			return root.Remove(rel)
		}
		if rel == "." {
			return deleteContents(root, rel)
		}
		return root.RemoveAll(rel)
	case schema.ActionDeleteContents:
		return deleteContents(root, rel)
	case schema.ActionDeleteGlob:
		files, err := globFiles(root, rel, it.Glob)
		if err != nil {
			return err
		}
		var errs []error
		for _, fi := range files {
			if err := root.Remove(path.Join(rel, fi.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	case schema.ActionGoCacheTrim:
		cut := now.Add(-time.Duration(unusedDays(it)) * 24 * time.Hour)
		var old []string
		err := fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if fi.ModTime().Before(cut) {
				old = append(old, p)
			}
			return nil
		})
		if err != nil {
			return err
		}
		var errs []error
		for _, p := range old {
			if err := root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	return fmt.Errorf("action %q deletes no path", it.Action)
}

// deleteContents removes each entry of the folder rel and keeps it.
func deleteContents(root *os.Root, rel string) error {
	entries, err := fs.ReadDir(root.FS(), rel)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := root.RemoveAll(path.Join(rel, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

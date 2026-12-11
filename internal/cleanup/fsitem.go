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
	// ErrOtherDevice means that an entry below the item is on another
	// device (a mount point). It stays.
	ErrOtherDevice = errors.New("an entry is on another device and stays")
	// ErrNeverBelow means that a folder below the item is on the never
	// list (for example a bind mount). It stays.
	ErrNeverBelow = errors.New("a folder of the never list is below the item and stays")
)

// fileKey is the identity of a file: device and inode.
type fileKey struct{ dev, ino uint64 }

func keyOf(fi fs.FileInfo) (fileKey, bool) {
	dev, ino, ok := fileID(fi)
	return fileKey{dev, ino}, ok
}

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

// openItem opens the item for the delete. A folder item opens as a root;
// a file item opens its parent folder as a root and gives the file name.
// It checks again that the opened folder or file is the inode of the
// fingerprint, so a parent folder that changes after checkItem cannot
// move the delete to another inode.
func openItem(root *os.Root, rel string, it schema.CleanupItem) (*os.Root, string, error) {
	want := fileKey{it.FP.Dev, it.FP.Ino}
	if it.FP.Kind == schema.FingerprintFile {
		dir, err := root.OpenRoot(path.Dir(rel))
		if err != nil {
			return nil, "", fmt.Errorf("%w: %v", ErrChanged, err)
		}
		name := path.Base(rel)
		fi, err := dir.Lstat(name)
		if err != nil {
			dir.Close()
			return nil, "", fmt.Errorf("%w: %v", ErrChanged, err)
		}
		if k, ok := keyOf(fi); !ok || k != want || !fi.Mode().IsRegular() {
			dir.Close()
			return nil, "", fmt.Errorf("%w: the file is not the checked file", ErrChanged)
		}
		return dir, name, nil
	}
	dir, err := root.OpenRoot(rel)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrChanged, err)
	}
	fi, err := dir.Stat(".")
	if err != nil {
		dir.Close()
		return nil, "", fmt.Errorf("%w: %v", ErrChanged, err)
	}
	if k, ok := keyOf(fi); !ok || k != want || !fi.IsDir() {
		dir.Close()
		return nil, "", fmt.Errorf("%w: the opened folder is not the checked folder", ErrChanged)
	}
	return dir, "", nil
}

// devWalk walks a tree on one device. It does not follow links. It does
// not go into a folder on another device (a mount point) or a folder of
// the never list (for example a bind mount): such an entry stays and
// gives an error.
type devWalk struct {
	dev   uint64
	never map[fileKey]bool
}

// visitFn gets an entry of the folder r.
type visitFn func(r *os.Root, name string, fi fs.FileInfo) error

// visit calls file for each entry below r that is not a folder, and dir
// for each folder after the entries in it. ErrTooBig stops the walk.
func (w devWalk) visit(r *os.Root, file, dir visitFn) error {
	entries, err := fs.ReadDir(r.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	add := func(err error) bool {
		if err != nil {
			errs = append(errs, err)
		}
		return errors.Is(err, ErrTooBig)
	}
	for _, e := range entries {
		name := e.Name()
		fi, err := r.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			add(err)
			continue
		}
		k, ok := keyOf(fi)
		if !ok || k.dev != w.dev {
			add(fmt.Errorf("%w: %s", ErrOtherDevice, name))
			continue
		}
		if !fi.IsDir() {
			if file != nil && add(file(r, name, fi)) {
				return ErrTooBig
			}
			continue
		}
		if w.never[k] {
			add(fmt.Errorf("%w: %s", ErrNeverBelow, name))
			continue
		}
		sub, err := r.OpenRoot(name)
		if err != nil {
			add(err)
			continue
		}
		si, err := sub.Stat(".")
		if err != nil || !os.SameFile(fi, si) {
			sub.Close()
			add(fmt.Errorf("%w: %s", ErrChanged, name))
			continue
		}
		err = w.visit(sub, file, dir)
		sub.Close()
		if add(err) {
			return ErrTooBig
		}
		if dir != nil && add(dir(r, name, fi)) {
			return ErrTooBig
		}
	}
	return errors.Join(errs...)
}

// globFiles gives the regular files directly in r whose names match glob
// and that are on the device dev. Links and folders are left out.
func globFiles(r *os.Root, glob string, dev uint64) ([]fs.FileInfo, error) {
	entries, err := fs.ReadDir(r.FS(), ".")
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
		fi, err := r.Lstat(e.Name())
		if err != nil {
			continue
		}
		if k, ok := keyOf(fi); ok && k.dev == dev && fi.Mode().IsRegular() {
			out = append(out, fi)
		}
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

func oldFile(it schema.CleanupItem, now time.Time) func(fs.FileInfo) bool {
	cut := now.Add(-time.Duration(unusedDays(it)) * 24 * time.Hour)
	return func(fi fs.FileInfo) bool { return fi.Mode().IsRegular() && fi.ModTime().Before(cut) }
}

// measure gives the bytes that deleteItem removes from the opened item
// (dir, and name for a file item). It stops with ErrTooBig past limit.
func measure(w devWalk, dir *os.Root, name string, it schema.CleanupItem, now time.Time, limit int64) (int64, error) {
	var n int64
	count := func(fi fs.FileInfo) error {
		if n += allocBytes(fi); n > limit {
			return ErrTooBig
		}
		return nil
	}
	if name != "" {
		fi, err := dir.Lstat(name)
		if err != nil {
			return 0, err
		}
		return n, count(fi)
	}
	switch it.Action {
	case schema.ActionDeleteGlob:
		files, err := globFiles(dir, it.Glob, w.dev)
		if err != nil {
			return 0, err
		}
		for _, fi := range files {
			if err := count(fi); err != nil {
				return n, err
			}
		}
		return n, nil
	case schema.ActionGoCacheTrim:
		old := oldFile(it, now)
		err := w.visit(dir, func(_ *os.Root, _ string, fi fs.FileInfo) error {
			if old(fi) {
				return count(fi)
			}
			return nil
		}, nil)
		return n, err
	}
	each := func(_ *os.Root, _ string, fi fs.FileInfo) error { return count(fi) }
	err := w.visit(dir, each, each)
	return n, err
}

// deleteItem removes the opened item and gives the freed bytes. root and
// rel remove the folder of a delete_tree item at the end. delete_tree of
// the allow root itself (rel ".") removes its contents and keeps it.
func deleteItem(w devWalk, root *os.Root, rel string, dir *os.Root, name string, it schema.CleanupItem, now time.Time) (int64, error) {
	var freed int64
	remove := func(r *os.Root, n string, fi fs.FileInfo) error {
		if err := r.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		freed += allocBytes(fi)
		return nil
	}
	if name != "" {
		fi, err := dir.Lstat(name)
		if err != nil {
			return 0, err
		}
		return freed, remove(dir, name, fi)
	}
	switch it.Action {
	case schema.ActionDeleteGlob:
		files, err := globFiles(dir, it.Glob, w.dev)
		if err != nil {
			return 0, err
		}
		var errs []error
		for _, fi := range files {
			errs = append(errs, remove(dir, fi.Name(), fi))
		}
		return freed, errors.Join(errs...)
	case schema.ActionGoCacheTrim:
		old := oldFile(it, now)
		err := w.visit(dir, func(r *os.Root, n string, fi fs.FileInfo) error {
			if old(fi) {
				return remove(r, n, fi)
			}
			return nil
		}, nil)
		return freed, err
	case schema.ActionDeleteContents, schema.ActionDeleteTree:
		if err := w.visit(dir, remove, remove); err != nil {
			return freed, err
		}
		if it.Action == schema.ActionDeleteContents || rel == "." {
			return freed, nil
		}
		// Remove the empty folder only when the name is still the checked inode.
		fi, err := root.Lstat(rel)
		if err != nil {
			return freed, err
		}
		if k, ok := keyOf(fi); !ok || k != (fileKey{it.FP.Dev, it.FP.Ino}) || !fi.IsDir() {
			return freed, fmt.Errorf("%w: the folder name now points to another inode", ErrChanged)
		}
		return freed, remove(root, rel, fi)
	}
	return 0, fmt.Errorf("action %q deletes no path", it.Action)
}

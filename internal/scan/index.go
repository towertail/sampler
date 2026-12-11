package scan

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// maxIndexDirs is the largest tree that the index keeps.
const maxIndexDirs = 2_000_000

// indexVersion changes when the index file changes. A file of another
// version is not usable.
const indexVersion = 2

var (
	ErrIndexBad      = errors.New("scan: index is not usable")
	ErrIndexTooLarge = errors.New("scan: index too large")
)

// IndexMeta holds the facts of one index.
type IndexMeta struct {
	Root string
	OS   string
	// Dev is the device of the root.
	Dev uint64
	// FullTS is the time of the last full walk. BuiltTS is the time of
	// the walk that made the index.
	FullTS  time.Time
	BuiltTS time.Time
	// FSUsed is fs.used at BuiltTS. It is 0 when the scan had no
	// filesystem.
	FSUsed int64
	Source string
	// The walk options that change the tree. An index with other
	// values is not usable.
	KeepFileBytes int64
	Globs         []string
}

// IndexStore keeps one size index for each scan root in a folder.
type IndexStore struct {
	dir string
}

// NewIndexStore returns the store in dir, for example
// ~/.towertail/scan-index.
func NewIndexStore(dir string) *IndexStore {
	return &IndexStore{dir: dir}
}

// indexFile is the content of an index file. Dirs is the tree in
// pre-order: the parent of a folder comes before it.
type indexFile struct {
	Version int
	Meta    IndexMeta
	Dirs    []indexDir
}

type indexDir struct {
	// Parent is the position of the parent in Dirs, -1 for the root.
	Parent   int32
	Name     string
	Own      int64
	OwnFiles int64
	Newest   int64
	Marks    uint8
	NoAccess bool
	MtimeNs  int64
	CtimeNs  int64
	Ino      uint64
	Dev      uint64
	Mtime    int64
	Big      []indexBig
	Globs    map[string]int64
}

type indexBig struct {
	Name  string
	Bytes int64
}

// path returns the file of the index of root.
func (s *IndexStore) path(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:16])+".gob.gz")
}

// Load reads the index of root. It returns an error that wraps
// os.ErrNotExist when there is no index, and ErrIndexBad when the file
// does not decode or holds another root.
func (s *IndexStore) Load(root string) (*Tree, IndexMeta, error) {
	f, err := os.Open(s.path(root))
	if err != nil {
		return nil, IndexMeta{}, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, IndexMeta{}, fmt.Errorf("%w: %v", ErrIndexBad, err)
	}
	var file indexFile
	if err := gob.NewDecoder(zr).Decode(&file); err != nil {
		return nil, IndexMeta{}, fmt.Errorf("%w: %v", ErrIndexBad, err)
	}
	if file.Version != indexVersion || file.Meta.Root != root || len(file.Dirs) == 0 || file.Dirs[0].Parent != -1 {
		return nil, IndexMeta{}, ErrIndexBad
	}
	t := newTree(root, file.Meta.OS)
	dirs := make([]*Dir, len(file.Dirs))
	for i, x := range file.Dirs {
		var d *Dir
		switch {
		case i == 0:
			d = t.Root
		case x.Parent < 0 || int(x.Parent) >= i:
			return nil, IndexMeta{}, ErrIndexBad
		default:
			d = dirs[x.Parent].addDir(x.Name)
		}
		d.own, d.ownFiles, d.newest = x.Own, x.OwnFiles, x.Newest
		d.marks, d.noAccess, d.globs = x.Marks, x.NoAccess, x.Globs
		d.mtimeNs, d.ctimeNs, d.ino = x.MtimeNs, x.CtimeNs, x.Ino
		d.dev, d.mtime = x.Dev, x.Mtime
		for _, b := range x.Big {
			d.big = append(d.big, File{name: b.Name, bytes: b.Bytes})
		}
		dirs[i] = d
	}
	for i, k := range t.Root.kids {
		k.top = i
	}
	return t, file.Meta, nil
}

// Save writes the full folder tree of t as the index of meta.Root. It
// writes a temp file and renames it, so a reader never sees a part of
// a file. It saves nothing and returns ErrIndexTooLarge for a tree of
// more than maxIndexDirs folders.
func (s *IndexStore) Save(t *Tree, meta IndexMeta) error {
	file := indexFile{Version: indexVersion, Meta: meta}
	var add func(d *Dir, parent int32) error
	add = func(d *Dir, parent int32) error {
		if len(file.Dirs) >= maxIndexDirs {
			return ErrIndexTooLarge
		}
		x := indexDir{
			Parent: parent, Name: d.name, Own: d.own, OwnFiles: d.ownFiles, Newest: d.newest,
			Marks: d.marks, NoAccess: d.noAccess, Globs: d.globs,
			MtimeNs: d.mtimeNs, CtimeNs: d.ctimeNs, Ino: d.ino, Dev: d.dev, Mtime: d.mtime,
		}
		for _, b := range d.big {
			x.Big = append(x.Big, indexBig{Name: b.name, Bytes: b.bytes})
		}
		file.Dirs = append(file.Dirs, x)
		pos := int32(len(file.Dirs) - 1)
		for _, k := range d.kids {
			if err := add(k, pos); err != nil {
				return err
			}
		}
		return nil
	}
	if err := add(t.Root, -1); err != nil {
		return err
	}

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600.
	tmp, err := os.CreateTemp(s.dir, ".index-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	zw, _ := gzip.NewWriterLevel(tmp, gzip.BestSpeed)
	err = gob.NewEncoder(zw).Encode(&file)
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(meta.Root))
}

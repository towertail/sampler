package cleanup

import "io/fs"

// Cleanup refuses Windows (unsupported_os). These stubs never match.

func fileID(fs.FileInfo) (dev, ino uint64, ok bool) { return 0, 0, false }

func allocBytes(fi fs.FileInfo) int64 { return fi.Size() }

var fileOwner = func(fs.FileInfo) (int, bool) { return 0, false }

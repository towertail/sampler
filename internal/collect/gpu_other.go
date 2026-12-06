//go:build !darwin

package collect

// newGPUReader returns nil: only macOS has GPU data.
func newGPUReader() gpuReader { return nil }

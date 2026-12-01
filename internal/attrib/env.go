package attrib

import (
	"bytes"
	"slices"
)

// Env holds the environment values of one process. It has only the keys
// that a profile may read.
type Env map[string]string

// Get returns the value of a key, or "".
func (e Env) Get(key string) string { return e[key] }

// only returns the entries of e for keys. It returns e when e has no other key.
func (e Env) only(keys []string) Env {
	if len(e) == 0 || len(keys) == 0 {
		return nil
	}
	if len(e) <= len(keys) {
		same := true
		for k := range e {
			if !slices.Contains(keys, k) {
				same = false
				break
			}
		}
		if same {
			return e
		}
	}
	out := make(Env, len(keys))
	for _, k := range keys {
		if v, ok := e[k]; ok {
			out[k] = v
		}
	}
	return out
}

// EnvReader reads the allow-listed environment values of a process.
type EnvReader interface {
	Read(pid int32, keys []string) Env
}

// ProcEnv reads the environment of a process from the OS.
type ProcEnv struct {
	raw func(pid int32) ([]byte, error)
}

// NewProcEnv returns a reader for the host OS.
func NewProcEnv() *ProcEnv { return &ProcEnv{raw: rawEnv} }

// Read copies only the values of keys and drops the raw buffer. A read
// error gives an empty Env. It never logs a value.
func (r *ProcEnv) Read(pid int32, keys []string) Env {
	if len(keys) == 0 {
		return nil
	}
	b, err := r.raw(pid)
	if err != nil {
		return nil
	}
	return parseEnv(b, keys)
}

// parseEnv parses NUL-separated KEY=VALUE pairs and keeps the keys in keys.
func parseEnv(raw []byte, keys []string) Env {
	out := Env{}
	for len(raw) > 0 {
		var item []byte
		if i := bytes.IndexByte(raw, 0); i >= 0 {
			item, raw = raw[:i], raw[i+1:]
		} else {
			item, raw = raw, nil
		}
		k, v, ok := bytes.Cut(item, []byte{'='})
		if !ok {
			continue
		}
		for _, want := range keys {
			if string(k) == want {
				out[want] = string(v)
				break
			}
		}
	}
	return out
}

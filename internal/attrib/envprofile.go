package attrib

import (
	"context"
	"slices"
	"strings"
)

// envProfile is one row of an env table. It finds a layer by the name of
// an ancestor and by env markers. The env of an ancestor holds the keys
// of the processes below it (see findStack).
type envProfile struct {
	kind string
	// marker is an env key that must be set. A set key is not empty, "0"
	// or "false". When value is not empty, the key must equal it.
	marker, value string
	// names are lower-case ancestor names. A trailing "*" is a prefix. A
	// leading and trailing "*" is a substring.
	names []string
	// strict makes the name a must. Else a row with a marker also matches
	// the outermost ancestor, for hosts where the app is not in the table.
	strict bool
	// ctx maps a ctx key to an env key.
	ctx map[string]string
	// fixed holds ctx values that do not come from the env.
	fixed map[string]string
	// when is an extra test on the env.
	when func(Env) bool
	// derive adds ctx values. Its env keys must be in keys.
	derive func(p Proc, env Env, ctx map[string]string)
	// keys are the env keys that when and derive read.
	keys []string
}

// EnvKeys lists the env keys that the row reads.
func (r envProfile) EnvKeys() []string {
	var out []string
	if r.marker != "" {
		out = append(out, r.marker)
	}
	for _, k := range r.ctx {
		out = append(out, k)
	}
	return append(out, r.keys...)
}

// Match tells whether the ancestor p is a layer of this row.
func (r envProfile) Match(p Proc, env Env) (Layer, bool) {
	if r.marker != "" && !r.markerSet(env) {
		return Layer{}, false
	}
	if r.when != nil && !r.when(env) {
		return Layer{}, false
	}
	if !r.nameMatches(p.Name) && !(r.marker != "" && !r.strict && p.PPID <= 1 && p.PID > 1) {
		return Layer{}, false
	}
	ctx := map[string]string{}
	for k, ek := range r.ctx {
		if v := env.Get(ek); v != "" {
			ctx[k] = v
		}
	}
	for k, v := range r.fixed {
		ctx[k] = v
	}
	if r.derive != nil {
		r.derive(p, env, ctx)
	}
	if len(ctx) == 0 {
		ctx = nil
	}
	return Layer{Kind: r.kind, Ctx: ctx}, true
}

func (r envProfile) markerSet(env Env) bool {
	v := env.Get(r.marker)
	if r.value != "" {
		return v == r.value
	}
	return v != "" && v != "0" && !strings.EqualFold(v, "false")
}

func (r envProfile) nameMatches(name string) bool {
	if len(r.names) == 0 {
		return false
	}
	name = normName(name)
	return slices.ContainsFunc(r.names, func(pat string) bool {
		switch {
		case len(pat) > 2 && strings.HasPrefix(pat, "*") && strings.HasSuffix(pat, "*"):
			return strings.Contains(name, pat[1:len(pat)-1])
		case strings.HasSuffix(pat, "*"):
			return strings.HasPrefix(name, pat[:len(pat)-1])
		}
		return name == pat
	})
}

// envDriver is a driver profile of env rows. The first row that matches
// gives the layer. The row sets the kind of the layer.
type envDriver struct {
	kind string
	rank int
	rows []envProfile
	keys []string
}

func newEnvDriver(kind string, rank int, rows ...envProfile) *envDriver {
	d := &envDriver{kind: kind, rank: rank, rows: rows}
	for _, r := range rows {
		d.keys = append(d.keys, r.EnvKeys()...)
	}
	slices.Sort(d.keys)
	d.keys = slices.Compact(d.keys)
	return d
}

func (d *envDriver) Kind() string      { return d.kind }
func (d *envDriver) Rank() int         { return d.rank }
func (d *envDriver) EnvKeys() []string { return d.keys }

func (d *envDriver) Match(p Proc, env Env) (Layer, bool) {
	for _, r := range d.rows {
		if l, ok := r.Match(p, env); ok {
			return l, true
		}
	}
	return Layer{}, false
}

func (d *envDriver) Detail(_ context.Context, l Layer) Layer { return l }

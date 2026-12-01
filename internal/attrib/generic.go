package attrib

import (
	"context"
	"maps"
	"slices"
)

// defaultGeneric maps the process name of a known agent to its kind.
var defaultGeneric = map[string]string{
	"cursor-agent": "cursor-agent",
	"aider":        "aider",
	"amp":          "amp",
	"goose":        "goose",
}

// Generic matches agents by the process name only.
type Generic struct {
	kinds map[string]string
}

// NewGeneric returns a profile for the names (process name to kind). A
// nil map gives the default list.
func NewGeneric(names map[string]string) *Generic {
	if names == nil {
		names = defaultGeneric
	}
	return &Generic{kinds: maps.Clone(names)}
}

func (g *Generic) Kind() string      { return "generic" }
func (g *Generic) EnvKeys() []string { return nil }

// ArgNames lists the names that need the argv (for the headless flags).
func (g *Generic) ArgNames() []string {
	return slices.Sorted(maps.Keys(g.kinds))
}

// Match accepts a process whose name is in the list, with or without ".exe".
func (g *Generic) Match(p Proc) bool {
	_, ok := g.kinds[normName(p.Name)]
	return ok
}

// Session sets the kind and the headless flag (-p, --print or run).
func (g *Generic) Session(p Proc, _ Env) Agent {
	a := Agent{Kind: g.kinds[normName(p.Name)]}
	for _, arg := range p.Args() {
		if arg == "-p" || arg == "--print" || arg == "run" {
			a.Headless = true
			break
		}
	}
	return a
}

func (g *Generic) Detail(_ context.Context, a Agent) Agent { return a }

// KindOf returns the kind of the agent that p runs.
func (g *Generic) KindOf(p Proc) string { return g.kinds[normName(p.Name)] }

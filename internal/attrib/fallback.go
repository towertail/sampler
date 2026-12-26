package attrib

import (
	"context"
	"runtime"
)

// Kinds of the fallback layers. The engine adds the detached layer.
const (
	KindShell    = "shell"
	KindDetached = "detached"
)

var shellNames = map[string]bool{
	"bash": true, "zsh": true, "fish": true, "sh": true, "dash": true, "ksh": true,
	"tcsh": true, "nu": true, "pwsh": true, "powershell": true, "cmd": true,
}

// shellGOOS is the OS of the shell rule. Tests set it.
var shellGOOS = runtime.GOOS

type shell struct{}

// NewShell returns the driver for an interactive shell. It has rank 20.
func NewShell() DriverProfile { return shell{} }

func (shell) Kind() string      { return KindShell }
func (shell) Rank() int         { return 20 }
func (shell) EnvKeys() []string { return nil }

// Match accepts a known shell name. On unix the shell needs a terminal.
func (shell) Match(p Proc, _ Env) (Layer, bool) {
	name := normName(p.Name)
	if !shellNames[name] {
		return Layer{}, false
	}
	if shellGOOS != "windows" && p.TTY == "" {
		return Layer{}, false
	}
	ctx := map[string]string{"shell": name}
	if p.TTY != "" {
		ctx["tty"] = p.TTY
	}
	return Layer{Kind: KindShell, Ctx: ctx}, true
}

func (shell) Detail(_ context.Context, l Layer) Layer { return l }

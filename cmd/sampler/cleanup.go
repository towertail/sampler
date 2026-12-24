package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/towertail/sampler/internal/cleanup"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/push"
	pkgcleanup "github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/schema"
)

// Hooks of the cleanup commands. Tests replace them.
var (
	cleanupEuid     = os.Geteuid
	cleanupGOOS     = runtime.GOOS
	cleanupUserHome = os.UserHomeDir
	cleanupNever    = cleanup.BuiltinNever
	trustPollEvery  = 2 * time.Second
	trustPollFor    = 10 * time.Minute
)

const restartNote = "The sampler reads a new cleanup.yaml only at start: restart it (towertail-sampler stop, then start)."

func cleanupCommand(stdout io.Writer) *cli.Command {
	return &cli.Command{
		Name:  "cleanup",
		Usage: "set up signed cleanup on this host (~/.towertail/cleanup.yaml)",
		Commands: []*cli.Command{
			{
				Name:  "init",
				Usage: "write cleanup.yaml (cleanup off, no keys) when it is not there",
				Flags: []cli.Flag{
					&cli.StringSliceFlag{Name: "allow", Usage: "folder where cleanup can delete (more than one is fine)"},
					&cli.StringSliceFlag{Name: "action", Usage: "known action that orders can use (default: the delete actions)"},
					&cli.StringFlag{Name: "max-bytes", Value: "50GB", Usage: "largest order, with KB/MB/GB or KiB/MiB/GiB"},
					&cli.BoolFlag{Name: "enable", Usage: "set enabled: true"},
					homeFlag(),
				},
				Action: func(ctx context.Context, c *cli.Command) error { return runCleanupInit(ctx, c, stdout) },
			},
			{
				Name:  "trust",
				Usage: "pin an approver key after a fingerprint check",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "name", Usage: "host name for the pairing, or the key name with --key-file"},
					&cli.StringFlag{Name: "key-file", Usage: "local mode: file with the SPKI key (PEM, base64 or DER), or - for stdin"},
					&cli.StringFlag{Name: "credential-id", Usage: "local mode: credential id (base64url)"},
					&cli.StringFlag{Name: "rp-id", Usage: "local mode: WebAuthn RP ID"},
					&cli.StringSliceFlag{Name: "origin", Usage: "local mode: allowed origin (more than one is fine)"},
					&cli.StringFlag{Name: "node-id", Usage: "local mode: node id of this host"},
					&cli.BoolFlag{Name: "yes", Usage: "local mode: do not ask"},
					homeFlag(),
				},
				Action: func(ctx context.Context, c *cli.Command) error { return runCleanupTrust(ctx, c, stdin, stdout) },
			},
			{
				Name:      "untrust",
				Usage:     "remove a pinned key",
				ArgsUsage: "FINGERPRINT",
				Flags:     []cli.Flag{homeFlag()},
				Action:    func(ctx context.Context, c *cli.Command) error { return runCleanupUntrust(ctx, c, stdout) },
			},
			{
				Name:   "status",
				Usage:  "print the policy, the keys, the never list and the last log lines",
				Flags:  []cli.Flag{homeFlag()},
				Action: func(ctx context.Context, c *cli.Command) error { return runCleanupStatus(ctx, c, stdout) },
			},
		},
	}
}

// cleanupGuard refuses root and Windows.
func cleanupGuard() error {
	if cleanupGOOS != "darwin" && cleanupGOOS != "linux" {
		return &exitError{code: 2, msg: "cleanup runs only on macOS and Linux"}
	}
	if cleanupEuid() == 0 {
		return &exitError{code: 2, msg: "cleanup does not run as root: run it as the user that owns the files"}
	}
	return nil
}

// cleanupEnv is the home and the never list of a cleanup command.
func cleanupEnv(c *cli.Command) (daemon.Home, string, cleanup.NeverList, error) {
	if err := cleanupGuard(); err != nil {
		return daemon.Home{}, "", cleanup.NeverList{}, err
	}
	userHome, err := cleanupUserHome()
	if err != nil || userHome == "" || !filepath.IsAbs(userHome) {
		return daemon.Home{}, "", cleanup.NeverList{}, &exitError{code: 2, msg: "the home folder is not known: set HOME to an absolute path"}
	}
	return daemon.NewHome(c.String("home")), userHome, cleanupNever(cleanupGOOS, userHome), nil
}

// readHostFile reads cleanup.yaml for a change. Exit code 2 when it is
// not there or not safe.
func readHostFile(h daemon.Home) (cleanup.File, error) {
	f, err := cleanup.ReadFile(h.CleanupPath(), cleanupEuid())
	if errors.Is(err, cleanup.ErrNoPolicy) {
		return f, &exitError{code: 2, msg: "not set up: run towertail-sampler cleanup init"}
	}
	if err != nil {
		return f, &exitError{code: 2, msg: err.Error()}
	}
	return f, nil
}

// writeHostFile checks f and writes it. A bad file is never written.
func writeHostFile(h daemon.Home, f cleanup.File, userHome string, never cleanup.NeverList) error {
	if _, err := f.Policy(userHome, never); err != nil {
		return &exitError{code: 2, msg: err.Error()}
	}
	return f.Write(h.CleanupPath())
}

func runCleanupInit(_ context.Context, c *cli.Command, stdout io.Writer) error {
	h, userHome, never, err := cleanupEnv(c)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(h.CleanupPath()); err == nil {
		return &exitError{code: 2, msg: h.CleanupPath() + " is there: edit it, or remove it first"}
	}
	f := cleanup.File{
		Enabled: c.Bool("enable"), MinApprovers: 1, Allow: c.StringSlice("allow"),
		Actions: cleanup.DefaultActions, MaxBytesPerOrder: c.String("max-bytes"),
	}
	if a := c.StringSlice("action"); len(a) > 0 {
		f.Actions = a
	}
	if err := writeHostFile(h, f, userHome, never); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Wrote %s (mode 0600).\nNext: towertail-sampler cleanup trust\n%s\n", h.CleanupPath(), restartNote)
	return nil
}

func runCleanupTrust(ctx context.Context, c *cli.Command, in io.Reader, stdout io.Writer) error {
	h, userHome, never, err := cleanupEnv(c)
	if err != nil {
		return err
	}
	f, err := readHostFile(h)
	if err != nil {
		return err
	}
	var a cleanup.FileApprover
	var nodeID, user string
	if c.IsSet("key-file") {
		a, err = localApprover(c, in)
		nodeID = c.String("node-id")
	} else {
		if c.Bool("yes") {
			return &exitError{code: 2, msg: "--yes needs --key-file: a person must compare the fingerprint"}
		}
		var key schema.CleanupTrustKey
		key, err = pairKey(ctx, c, h, stdout)
		if err == nil {
			a, err = approverOfKey(key)
			nodeID, user = key.NodeID, key.User
		}
	}
	if err != nil {
		return err
	}
	// A server can put terminal codes in these texts to change the prompt.
	if cleanup.HasControl(a.Name) || cleanup.HasControl(user) || cleanup.HasControl(nodeID) {
		return &exitError{code: 1, msg: "the key name, user or node id has control characters: not trusted"}
	}
	if _, err := a.Parse(); err != nil {
		return &exitError{code: 2, msg: "bad key: " + cleanup.SafeText(err.Error())}
	}

	fmt.Fprintf(stdout, "Key:         %s\n", a.Name)
	if user != "" {
		fmt.Fprintf(stdout, "User:        %s\n", user)
	}
	fmt.Fprintf(stdout, "Fingerprint: %s\n", a.Fingerprint)
	if nodeID != "" && f.NodeID != "" && nodeID != f.NodeID {
		fmt.Fprintf(stdout, "The node id changes from %s to %s.\n", cleanup.SafeText(f.NodeID), nodeID)
	}
	if !c.Bool("yes") {
		fmt.Fprint(stdout, "Trust this key? Compare the fingerprint with the app. [y/N] ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			fmt.Fprintln(stdout, "Not trusted.")
			return &exitError{code: 1, msg: "the key is not trusted"}
		}
	}
	f.Approvers = slices.DeleteFunc(f.Approvers, func(o cleanup.FileApprover) bool { return o.Fingerprint == a.Fingerprint })
	f.Approvers = append(f.Approvers, a)
	if nodeID != "" {
		f.NodeID = nodeID
	}
	if err := writeHostFile(h, f, userHome, never); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Trusted %s.\n", a.Fingerprint)
	if !f.Enabled {
		fmt.Fprintln(stdout, "Cleanup is still off: set enabled: true in "+h.CleanupPath()+".")
	}
	return nil
}

// localApprover reads the key of --key-file (local mode, no server).
func localApprover(c *cli.Command, in io.Reader) (cleanup.FileApprover, error) {
	var raw []byte
	var err error
	if p := c.String("key-file"); p == "-" {
		raw, err = io.ReadAll(io.LimitReader(in, 64<<10))
	} else {
		raw, err = os.ReadFile(p)
	}
	if err != nil {
		return cleanup.FileApprover{}, err
	}
	spki, err := parseKeyText(raw)
	if err != nil {
		return cleanup.FileApprover{}, &exitError{code: 2, msg: err.Error()}
	}
	for _, f := range []string{"credential-id", "rp-id", "origin", "name"} {
		if !c.IsSet(f) {
			return cleanup.FileApprover{}, &exitError{code: 2, msg: "--key-file needs --" + f}
		}
	}
	return cleanup.FileApprover{
		Name: c.String("name"), Key: base64.StdEncoding.EncodeToString(spki), Fingerprint: pkgcleanup.Fingerprint(spki),
		CredentialID: c.String("credential-id"), RPID: c.String("rp-id"), Origins: c.StringSlice("origin"),
	}, nil
}

// parseKeyText reads an SPKI key as PEM, base64 or DER.
func parseKeyText(raw []byte) ([]byte, error) {
	if b, _ := pem.Decode(raw); b != nil {
		if b.Type != "PUBLIC KEY" {
			return nil, fmt.Errorf("PEM type %q is not PUBLIC KEY", b.Type)
		}
		return b.Bytes, nil
	}
	if len(raw) > 0 && raw[0] == 0x30 {
		return raw, nil
	}
	s := string(bytes.TrimSpace(raw))
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("the key is not PEM, base64 or DER")
}

// approverOfKey makes the file entry of a pairing key.
func approverOfKey(k schema.CleanupTrustKey) (cleanup.FileApprover, error) {
	spki, err := base64.StdEncoding.DecodeString(k.PublicKey)
	if err != nil {
		return cleanup.FileApprover{}, &exitError{code: 1, msg: "the server sent a bad key: " + err.Error()}
	}
	return cleanup.FileApprover{
		Name: k.Name, Key: k.PublicKey, Fingerprint: pkgcleanup.Fingerprint(spki),
		CredentialID: k.CredentialID, RPID: k.RPID, Origins: k.Origins,
	}, nil
}

// pairKey opens a pairing on the server and waits for the key.
func pairKey(ctx context.Context, c *cli.Command, h daemon.Home, stdout io.Writer) (schema.CleanupTrustKey, error) {
	cfg, err := h.LoadConfig()
	token, tokErr := h.LoadToken()
	if err != nil || tokErr != nil || cfg.Endpoint == "" {
		return schema.CleanupTrustKey{}, &exitError{code: 2, msg: "not set up: run towertail-sampler start with --endpoint first, or use --key-file"}
	}
	name := c.String("name")
	if name == "" {
		name, _ = os.Hostname()
	}
	tc := cleanup.NewTrustClient(cfg.Endpoint, token, cfg.Insecure)
	start, err := tc.Start(ctx, name, machineID())
	if err != nil {
		return schema.CleanupTrustKey{}, err
	}
	fmt.Fprintf(stdout, "Code: %s\nEnter the code in the Towertail app (approver keys, trust a host). It expires at %s.\n", cleanup.SafeText(start.Code), cleanup.SafeText(start.ExpiresTS))
	ctx, cancel := context.WithTimeout(ctx, trustPollFor)
	defer cancel()
	t := time.NewTicker(trustPollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return schema.CleanupTrustKey{}, &exitError{code: 1, msg: "no key came in time"}
		case <-t.C:
		}
		poll, err := tc.Poll(ctx, start.PairingID)
		if err != nil {
			if errors.Is(err, cleanup.ErrPlan) {
				return schema.CleanupTrustKey{}, err
			}
			continue
		}
		switch poll.State {
		case schema.TrustReady:
			if poll.Key == nil {
				return schema.CleanupTrustKey{}, errors.New("the server sent no key")
			}
			return *poll.Key, nil
		case schema.TrustExpired:
			return schema.CleanupTrustKey{}, &exitError{code: 1, msg: "the pairing expired"}
		}
	}
}

func runCleanupUntrust(_ context.Context, c *cli.Command, stdout io.Writer) error {
	h, userHome, never, err := cleanupEnv(c)
	if err != nil {
		return err
	}
	fp := c.Args().First()
	if fp == "" {
		return &exitError{code: 2, msg: "give the fingerprint of the key"}
	}
	f, err := readHostFile(h)
	if err != nil {
		return err
	}
	n := len(f.Approvers)
	f.Approvers = slices.DeleteFunc(f.Approvers, func(a cleanup.FileApprover) bool { return a.Fingerprint == fp })
	if len(f.Approvers) == n {
		return &exitError{code: 1, msg: "no key with the fingerprint " + fp}
	}
	if err := writeHostFile(h, f, userHome, never); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Removed %s.\n", fp)
	return nil
}

func runCleanupStatus(_ context.Context, c *cli.Command, stdout io.Writer) error {
	h, userHome, never, err := cleanupEnv(c)
	if err != nil {
		return err
	}
	pol, err := cleanup.LoadPolicy(h.CleanupPath(), userHome, cleanupEuid(), never)
	fmt.Fprintf(stdout, "File: %s\n", h.CleanupPath())
	switch {
	case errors.Is(err, cleanup.ErrNoPolicy):
		fmt.Fprintln(stdout, "Cleanup is off: run towertail-sampler cleanup init.")
		return &exitError{code: 2, msg: "not set up"}
	case err != nil:
		fmt.Fprintf(stdout, "Error: %v\n", err)
		return &exitError{code: 2, msg: "bad cleanup.yaml"}
	}
	fmt.Fprintf(stdout, "Stops from the web: %v\n", pol.StopEnabled)
	fmt.Fprintf(stdout, "Enabled: %v\nNode: %s\nMin approvers: %d\nMax bytes per order: %d\n", pol.Enabled, cleanup.SafeText(pol.NodeID), pol.MinApprovers, pol.MaxBytesPerOrder)
	fmt.Fprintf(stdout, "Allow:\n")
	for _, a := range pol.Allow {
		fmt.Fprintf(stdout, "  %s\n", a)
	}
	fmt.Fprintf(stdout, "Actions: %s\nApprovers:\n", strings.Join(pol.Actions, ", "))
	for _, k := range pol.Keys {
		fmt.Fprintf(stdout, "  %s  %s\n", k.Fingerprint, k.Name)
	}
	exact, tree := never.Paths()
	fmt.Fprintf(stdout, "Never (the folder and all above it): %s\n", strings.Join(exact, ", "))
	fmt.Fprintf(stdout, "Never (the folder and all in it): %s\n", strings.Join(tree, ", "))
	b, _ := os.ReadFile(h.CleanupLogPath())
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	fmt.Fprintln(stdout, "Last log lines:")
	for _, l := range lines[max(0, len(lines)-10):] {
		if l != "" {
			fmt.Fprintf(stdout, "  %s\n", l)
		}
	}
	return nil
}

// cleanupPush gives the push hooks of one Runner, so cleanup and stops
// share the state. They are on only when cleanup.yaml is there at start.
func cleanupPush(h daemon.Home, log io.Writer) (push.CleanupFn, push.PolicyFn, push.StopFn) {
	if cleanupGOOS != "darwin" && cleanupGOOS != "linux" {
		return nil, nil, nil
	}
	if _, err := os.Lstat(h.CleanupPath()); err != nil {
		return nil, nil, nil
	}
	r, err := cleanup.NewRunner(cleanup.Config{Home: h, MachineID: machineID(), Stderr: log})
	if err != nil {
		fmt.Fprintf(log, "cleanup: off: %v\n", err)
		return nil, nil, nil
	}
	fmt.Fprintf(log, "cleanup: on, host file %s\n", h.CleanupPath())
	return r.Run, r.PolicyReport, r.Stop
}

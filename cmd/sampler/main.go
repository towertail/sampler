package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/push"
	"github.com/towertail/sampler/internal/scan"
	"github.com/towertail/sampler/internal/version"
	"github.com/towertail/sampler/pkg/schema"
)

type options struct {
	interval      time.Duration
	noDisk        bool
	noNet         bool
	noProc        bool
	noPorts       bool
	noHealth      bool
	noDocker      bool
	noNFSLog      bool
	noProcCwd     bool
	noAgents      bool
	topN          int
	procScanMax   int
	maxRuntime    time.Duration
	portsInterval time.Duration
	portsMax      int
}

// run is kept as the legacy test surface (main_test.go calls it).
// urfave/cli replaces argument parsing but still dispatches into the
// same sample-building code paths below.
func run(args []string, stdout io.Writer, stderr io.Writer) int {
	app := newCLI(stdout, stderr)
	if err := app.Run(context.Background(), append([]string{"towertail-sampler"}, args...)); err != nil {
		fmt.Fprintln(stderr, err)
		if ee, ok := err.(*exitError); ok {
			return ee.code
		}
		return 1
	}
	return 0
}

func main() {
	code := run(os.Args[1:], os.Stdout, os.Stderr)
	os.Exit(code)
}

// exitError is thrown by subcommands that want a specific exit code.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// nfsStateHome returns the folder of the one-shot NFS state. Tests replace it.
var nfsStateHome = func() daemon.Home { return daemon.NewHome("") }

func newCLI(stdout, stderr io.Writer) *cli.Command {
	return &cli.Command{
		Name:  "towertail-sampler",
		Usage: "Towertail host metrics sampler",
		// The custom --version flag below prints the one-line format.
		HideVersion: true,
		Writer:      stdout,
		ErrWriter:   stderr,
		// Legacy top-level flags — preserved so the Mac-side bootstrap
		// that invokes `towertail-sampler --version`, `--once`, and
		// `--self-check` over SSH keeps working untouched.
		Flags: append(metricGatingFlags(),
			&cli.BoolFlag{Name: "once", Usage: "emit one sample and exit"},
			&cli.DurationFlag{Name: "interval", Usage: "emit NDJSON every <dur>"},
			&cli.BoolFlag{Name: "version", Aliases: []string{"V"}, Usage: "print version and exit"},
			&cli.BoolFlag{Name: "self-check", Usage: "verify the binary runs on this host"},
			&cli.DurationFlag{Name: "max-runtime", Usage: "exit after this duration (streaming modes only; 0 = no limit)"},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			return runRoot(ctx, c, stdout)
		},
		Commands: []*cli.Command{
			{
				Name:  "once",
				Usage: "emit one sample and exit",
				Flags: metricGatingFlags(),
				Action: func(ctx context.Context, c *cli.Command) error {
					return runOnce(gatingFromCmd(c), stdout)
				},
			},
			{
				Name:  "stream",
				Usage: "emit NDJSON at --interval",
				Flags: append(metricGatingFlags(),
					&cli.DurationFlag{Name: "interval", Value: time.Second, Usage: "tick duration"},
					&cli.DurationFlag{Name: "max-runtime", Usage: "exit after this duration (0 = no limit)"},
				),
				Action: func(ctx context.Context, c *cli.Command) error {
					opts := gatingFromCmd(c)
					opts.interval = c.Duration("interval")
					opts.maxRuntime = c.Duration("max-runtime")
					return runStream(ctx, opts, stdout)
				},
			},
			{
				Name:  "push",
				Usage: "[experimental] collect samples and push to a Towertail server",
				Flags: append(metricGatingFlags(),
					&cli.StringFlag{Name: "endpoint", Usage: "server base URL", Required: true, Sources: cli.EnvVars("TOWERTAIL_ENDPOINT")},
					&cli.StringFlag{Name: "token", Usage: "sampler bearer token", Sources: cli.EnvVars("TOWERTAIL_TOKEN")},
					&cli.StringFlag{Name: "token-file", Usage: "file containing the bearer token"},
					&cli.DurationFlag{Name: "interval", Value: push.DefaultInterval, Usage: "sample cadence"},
					&cli.DurationFlag{Name: "flush", Value: 5 * time.Second, Usage: "max flush period"},
					&cli.IntFlag{Name: "batch", Value: 10, Usage: "max samples per batch"},
					&cli.IntFlag{Name: "buffer", Value: 1000, Usage: "ring buffer size"},
					&cli.BoolFlag{Name: "allow-control", Usage: "allow server-issued control messages (kill_process, with children)"},
					&cli.BoolFlag{Name: "allow-disk-scan", Usage: "allow server-issued disk scans (disk_scan)"},
					&cli.DurationFlag{Name: "heartbeat", Value: 15 * time.Second, Usage: "control long-poll cadence"},
					&cli.BoolFlag{Name: "insecure", Usage: "accept self-signed TLS certs"},
				),
				Action: func(ctx context.Context, c *cli.Command) error {
					opts := gatingFromCmd(c)
					opts.interval = c.Duration("interval")
					token, err := resolveToken(c, stdin)
					if err != nil {
						return err
					}
					pcfg := push.Config{
						Endpoint:      c.String("endpoint"),
						Token:         token,
						Interval:      opts.interval,
						FlushInterval: c.Duration("flush"),
						BatchSize:     c.Int("batch"),
						Buffer:        c.Int("buffer"),
						AllowControl:  c.Bool("allow-control"),
						AllowDiskScan: c.Bool("allow-disk-scan"),
						ScanIndexDir:  daemon.NewHome("").ScanIndexDir(),
						Heartbeat:     c.Duration("heartbeat"),
						Insecure:      c.Bool("insecure"),
						UserAgent:     userAgent(),
					}
					var ag *agentState
					if !opts.noAgents {
						ag = newAgentState(true, false)
						defer ag.close()
					}
					sw := newProcCwdSwitch(opts.noProcCwd, nil, stderr)
					pcfg.OnProcCwd = sw.Apply
					if ag != nil {
						pcfg.AgentDetail = ag.detailFn(sw)
					}
					pcfg.Cleanup, pcfg.CleanupPolicy = cleanupPush(daemon.NewHome(""), stderr)
					smp := newSampler(opts, ag, true)
					defer smp.close()
					return runPush(ctx, pcfg, sw.sampleFn(smp), daemon.Home{}, nil, stderr)
				},
			},
			{
				Name:   "start",
				Usage:  "run the sampler in the background and push to a Towertail server",
				Flags:  startFlags(),
				Action: runStart,
			},
			{
				Name:   "stop",
				Usage:  "stop the background sampler",
				Flags:  []cli.Flag{homeFlag()},
				Action: runStop,
			},
			{
				Name:   "status",
				Usage:  "print the state of the background sampler as one JSON line",
				Flags:  []cli.Flag{homeFlag()},
				Action: runStatus,
			},
			bootCommand(),
			cleanupCommand(stdout),
			{
				Name:  "agents",
				Usage: "write the detail of one process and its AI agent as one JSON line",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "pid", Usage: "pid of the process"},
					&cli.StringFlag{Name: "start", Usage: "start_ts of the process, from a sample"},
					&cli.BoolFlag{Name: "no-proc-cwd", Usage: "do not send the working folder and repo of processes"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					return runAgents(ctx, c, stdout)
				},
			},
			{
				Name:  "kill",
				Usage: "stop a process, and with --tree its children, and write one JSON line",
				Flags: []cli.Flag{
					&cli.IntFlag{Name: "pid", Usage: "pid of the process"},
					&cli.StringFlag{Name: "start", Usage: "start_ts of the process, from a sample"},
					&cli.BoolFlag{Name: "tree", Usage: "stop the children too, deepest first"},
					&cli.IntFlag{Name: "grace", Value: 5, Usage: "seconds between the soft stop and the hard stop (0 to 60; 0 stops hard at once)"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					return runKill(ctx, c, stdout)
				},
			},
			{
				Name:  "scan",
				Usage: "scan the disk usage below a folder and write NDJSON lines",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "root", Usage: "folder to scan (default: home)"},
					&cli.IntFlag{Name: "max-depth", Value: scan.DefaultMaxDepth, Usage: "depth of the tree in the result"},
					&cli.StringFlag{Name: "min-bytes", Value: "50MB", Usage: "smallest node in the result, with KB/MB/GB or KiB/MiB/GiB"},
					&cli.FloatFlag{Name: "min-frac", Value: scan.DefaultMinFrac, Usage: "smallest node in the result, as a fraction of the root"},
					&cli.DurationFlag{Name: "progress-interval", Value: time.Second, Usage: "time between progress lines"},
					&cli.StringFlag{Name: "mode", Value: schema.ScanModeFull, Usage: "full or incremental (incremental turns on --index)"},
					&cli.BoolFlag{Name: "index", Usage: "read and write the size index of the root"},
					&cli.StringFlag{Name: "index-dir", Hidden: true, Usage: "folder of the size index (default: ~/.towertail/scan-index)"},
				},
				Action: func(ctx context.Context, c *cli.Command) error {
					return runScan(ctx, c, stdout)
				},
			},
			{
				Name:  "version",
				Usage: "print version",
				Action: func(ctx context.Context, c *cli.Command) error {
					printVersion(stdout)
					return nil
				},
			},
			{
				Name:  "self-check",
				Usage: "collect one sample, throw it away, print 'ok'",
				Action: func(ctx context.Context, c *cli.Command) error {
					runSelfCheck(stdout)
					return nil
				},
			},
		},
	}
}

// metricGatingFlags are the shared --no-* / --top-n / --ports-* flags.
func metricGatingFlags() []cli.Flag {
	return []cli.Flag{
		&cli.BoolFlag{Name: "no-disk", Usage: "skip disk collection"},
		&cli.BoolFlag{Name: "no-net", Usage: "skip net collection"},
		&cli.BoolFlag{Name: "no-proc", Usage: "skip per-process collection"},
		&cli.BoolFlag{Name: "no-ports", Usage: "skip per-process ports collection"},
		&cli.BoolFlag{Name: "no-health", Usage: "skip host health collection"},
		&cli.BoolFlag{Name: "no-docker", Usage: "skip the Docker usage in the health block"},
		&cli.BoolFlag{Name: "no-nfs-log", Usage: "do not read the kernel log for NFS events"},
		&cli.BoolFlag{Name: "no-proc-cwd", Usage: "do not send the working folder and repo of processes"},
		&cli.BoolFlag{Name: "no-agents", Usage: "do not attribute processes to AI sessions"},
		&cli.IntFlag{Name: "top-n", Value: collect.DefaultProcTopN, Usage: "top-N cap for process list"},
		&cli.IntFlag{Name: "proc-scan-max", Value: collect.DefaultProcScanMax, Usage: "skip the per-process scan above this process count (0 = no limit)"},
		&cli.DurationFlag{Name: "ports-interval", Value: collect.DefaultPortsInterval, Usage: "ports refresh cadence in streaming mode"},
		&cli.IntFlag{Name: "ports-max", Value: collect.DefaultPortsMaxConn, Usage: "max connections enumerated per ports refresh"},
	}
}

func gatingFromCmd(c *cli.Command) options {
	return options{
		noDisk:        c.Bool("no-disk"),
		noNet:         c.Bool("no-net"),
		noProc:        c.Bool("no-proc"),
		noPorts:       c.Bool("no-ports"),
		noHealth:      c.Bool("no-health"),
		noDocker:      c.Bool("no-docker"),
		noNFSLog:      c.Bool("no-nfs-log"),
		noProcCwd:     c.Bool("no-proc-cwd"),
		noAgents:      c.Bool("no-agents"),
		topN:          c.Int("top-n"),
		procScanMax:   c.Int("proc-scan-max"),
		portsInterval: c.Duration("ports-interval"),
		portsMax:      c.Int("ports-max"),
	}
}

// runRoot dispatches the legacy top-level flag modes. If none match it
// defaults to --once (matches the docs/wire-format.md §3.1 contract).
func runRoot(ctx context.Context, c *cli.Command, stdout io.Writer) error {
	// --version / --self-check short-circuit even when other flags are set.
	if c.Bool("version") {
		printVersion(stdout)
		return nil
	}
	if c.Bool("self-check") {
		runSelfCheck(stdout)
		return nil
	}
	opts := gatingFromCmd(c)
	opts.interval = c.Duration("interval")
	opts.maxRuntime = c.Duration("max-runtime")
	if opts.interval > 0 {
		return runStream(ctx, opts, stdout)
	}
	return runOnce(opts, stdout)
}

// runSelfCheck collects one sample without ports, discards it and prints ok.
func runSelfCheck(w io.Writer) {
	opts := options{procScanMax: collect.DefaultProcScanMax, noPorts: true, noDocker: true, noNFSLog: true}
	smp := newSampler(opts, nil, false)
	smp.persist = false
	_ = smp.build(50*time.Millisecond, false)
	smp.close()
	fmt.Fprintln(w, "ok")
}

// printVersion writes the same string as host.sampler in a sample.
func printVersion(w io.Writer) {
	fmt.Fprintf(w, "towertail-sampler %s\n", version.String())
}

func runOnce(opts options, stdout io.Writer) error {
	// One-shot: always do a fresh ports scan. The --ports-interval
	// flag is meaningful only in streaming mode.
	var ag *agentState
	if !opts.noAgents {
		ag = newAgentState(false, true)
	}
	smp := newSampler(opts, ag, false)
	s := smp.build(collect.SampleWindow, opts.noProcCwd)
	err := writeJSON(stdout, s)
	smp.close()
	if ag != nil {
		ag.close()
	}
	return err
}

func runStream(ctx context.Context, opts options, stdout io.Writer) error {
	if opts.interval <= 0 {
		opts.interval = time.Second
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Watchdog: if the parent (an SSH session) dies, sshd closes our
	// stdin. Without this, we'd only notice the disconnect on the next
	// stdout write — and if the controlling pipe goes half-open the
	// process can linger indefinitely. A goroutine reading stdin returns
	// on EOF / read error and cancels the context, so the loop exits.
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()

	// Optional self-imposed lifetime cap. Bounds the worst case if the
	// stdin watchdog never trips (e.g. some sshd configs that don't
	// close the pipe promptly).
	if opts.maxRuntime > 0 {
		t := time.AfterFunc(opts.maxRuntime, cancel)
		defer t.Stop()
	}

	var ag *agentState
	if !opts.noAgents {
		ag = newAgentState(true, false)
		defer ag.close()
	}

	// The ports runner runs every ports-interval. The ticks between
	// repeat its snapshot, so a new client gets data within one tick.
	smp := newSampler(opts, ag, true)
	defer smp.close()

	// Emit the first sample immediately.
	s := smp.build(collect.SampleWindow, opts.noProcCwd)
	if err := writeJSON(stdout, s); err != nil {
		return err
	}
	ticker := time.NewTicker(opts.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sig:
			return nil
		case <-ticker.C:
			s := smp.build(collect.SampleWindow, opts.noProcCwd)
			if err := writeJSON(stdout, s); err != nil {
				return err
			}
		}
	}
}

// stdin is read by the scan command. A scan stops on EOF. Tests set it.
var stdin io.Reader = os.Stdin

// runScan writes progress lines and then one result, error or cancelled
// line. The exit code is 0 for a result or cancelled line, 1 for an
// error line and 2 for a bad flag.
func runScan(ctx context.Context, c *cli.Command, stdout io.Writer) error {
	var mu sync.Mutex
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	write := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(v)
	}
	fail := func(code int, err error) error {
		write(schema.ScanError{T: schema.ScanLineError, V: schema.ScanVersion, Message: err.Error()})
		return &exitError{code: code, msg: "scan: " + err.Error()}
	}

	minBytes, err := scan.ParseSize(c.String("min-bytes"))
	if err != nil {
		return fail(2, err)
	}
	if f := c.Float("min-frac"); f < 0 || f >= 1 {
		return fail(2, fmt.Errorf("--min-frac must be in [0, 1)"))
	}
	mode := c.String("mode")
	if mode != schema.ScanModeFull && mode != schema.ScanModeIncremental {
		return fail(2, fmt.Errorf("--mode must be full or incremental"))
	}
	indexDir := ""
	if c.Bool("index") || mode == schema.ScanModeIncremental {
		if indexDir = c.String("index-dir"); indexDir == "" {
			indexDir = daemon.NewHome("").ScanIndexDir()
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		select {
		case <-sig:
			cancel()
		case <-ctx.Done():
		}
	}()
	in := stdin
	go func() {
		_, _ = io.Copy(io.Discard, in)
		cancel()
	}()

	if err := scan.LowerPriority(); err != nil {
		fmt.Fprintln(c.ErrWriter, "scan: lower priority:", err)
	}
	s := scan.NewScanner(scan.Config{
		Root:             c.String("root"),
		MaxDepth:         c.Int("max-depth"),
		MinBytes:         minBytes,
		MinFrac:          c.Float("min-frac"),
		ProgressInterval: c.Duration("progress-interval"),
		Mode:             mode,
		IndexDir:         indexDir,
	})
	res, err := s.Run(ctx, func(p schema.ScanProgress) { write(p) })
	switch {
	case err != nil && ctx.Err() != nil:
		write(schema.ScanCancelled{T: schema.ScanLineCancelled, V: schema.ScanVersion})
		return nil
	case err != nil:
		return fail(1, err)
	}
	for _, e := range res.Errors {
		fmt.Fprintln(c.ErrWriter, "scan:", e)
	}
	write(res)
	return nil
}

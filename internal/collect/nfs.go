package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/towertail/sampler/pkg/schema"
)

const (
	// nfsRingLen is 10 full minutes and the current minute.
	nfsRingLen    = 11
	nfsWindowMin  = 10
	nfsRateFactor = 60 / nfsWindowMin
	// nfsStateAge is the oldest state that Load accepts.
	nfsStateAge = nfsWindowMin * time.Minute
	// nfsLogEvery is the shortest gap between two log reads in --once mode.
	nfsLogEvery = time.Minute
	// nfsLogOverlap makes a read start a little before the last one ended.
	nfsLogOverlap = 5 * time.Second
	nfsStateV     = 1
)

// nfsResetCodes are the errors of a failed mirror mount that mean that the
// server dropped the connection: ECONNRESET and EPIPE.
var nfsResetCodes = map[int]bool{54: true, 32: true}

type nfsEventKind int

const (
	// nfsMountFailed is a failed mirror mount that is not a reset.
	nfsMountFailed nfsEventKind = iota + 1
	// nfsReset is a failed mirror mount with a reset error. It counts as a
	// mount and as a reset.
	nfsReset
	nfsNotResponding
)

type nfsEvent struct {
	source string
	kind   nfsEventKind
}

var (
	mirrorMountRe   = regexp.MustCompile(`^nfs: mirror mount of (.+?) on /.* failed \((\d+)\)$`)
	notRespondingRe = regexp.MustCompile(`^nfs server (.+): not responding`)
)

// parseNFSLog reads the message of one kernel log line of sender nfs.
func parseNFSLog(msg string) (nfsEvent, bool) {
	if m := mirrorMountRe.FindStringSubmatch(msg); m != nil {
		src, _ := nfsSource(m[1], "nfs")
		code, _ := strconv.Atoi(m[2])
		if nfsResetCodes[code] {
			return nfsEvent{source: src, kind: nfsReset}, true
		}
		return nfsEvent{source: src, kind: nfsMountFailed}, true
	}
	if m := notRespondingRe.FindStringSubmatch(msg); m != nil {
		src, _ := nfsSource(m[1], "nfs")
		return nfsEvent{source: src, kind: nfsNotResponding}, true
	}
	return nfsEvent{}, false
}

// nfsSource gives the source of a mount: OrbStack for the OrbStack
// device, else the host name of the server. It gives false for a mount
// that is not NFS.
func nfsSource(device, fstype string) (string, bool) {
	if strings.HasPrefix(device, "OrbStack:") {
		return schema.NFSSourceOrbStack, true
	}
	switch strings.ToLower(fstype) {
	case "nfs", "nfs4":
	default:
		return "", false
	}
	host, _, ok := strings.Cut(device, ":/")
	if !ok {
		host, _, ok = strings.Cut(device, ":")
	}
	if !ok || host == "" {
		return "nfs", true
	}
	return host, true
}

// NFSLogSink takes the lines of the kernel log reader.
type NFSLogSink interface {
	ObserveLog(line []byte)
	SetLogRunning(on bool)
}

type nfsCount struct {
	Mounts  int `json:"mounts,omitempty"`
	Resets  int `json:"resets,omitempty"`
	NotResp int `json:"not_responding,omitempty"`
}

func (c nfsCount) zero() bool { return c == nfsCount{} }

func (c *nfsCount) plus(o nfsCount) {
	c.Mounts += o.Mounts
	c.Resets += o.Resets
	c.NotResp += o.NotResp
}

type nfsBucket struct {
	Min int64 `json:"m"`
	nfsCount
}

// nfsRing holds the counts of the last minutes of one source. The slot of
// a minute is the minute modulo the ring length.
type nfsRing [nfsRingLen]nfsBucket

func (r *nfsRing) add(min int64, c nfsCount) {
	b := &r[min%nfsRingLen]
	switch {
	case b.Min > min:
		return
	case b.Min < min:
		*b = nfsBucket{Min: min}
	}
	b.plus(c)
}

// sum adds the full minutes before cur.
func (r *nfsRing) sum(cur int64) nfsCount {
	var c nfsCount
	for m := cur - nfsWindowMin; m < cur; m++ {
		if b := r[((m%nfsRingLen)+nfsRingLen)%nfsRingLen]; b.Min == m {
			c.plus(b.nfsCount)
		}
	}
	return c
}

// stale tells that no bucket can still count in a window that ends at cur.
func (r *nfsRing) stale(cur int64) bool {
	for _, b := range r {
		if b.Min >= cur-nfsWindowMin && !b.zero() {
			return false
		}
	}
	return true
}

// NFSActivity counts the NFS mounts and the connection resets of each
// source over the last 10 full minutes.
type NFSActivity struct {
	now func() time.Time

	mu       sync.Mutex
	rings    map[string]*nfsRing
	mounts   map[uint64]struct{}
	haveBase bool
	// current counts the NFS mounts of the last read, by source.
	current map[string]int
	// start is the first minute that the counts cover. Zero means none.
	start int64
	errs  []string

	logRunning bool
	// logSeen is the last time that a log reader ran.
	logSeen time.Time
	// tried is the start of the last log read of --once mode.
	tried time.Time
	// eventAt is the time of the last log line of --once mode.
	eventAt time.Time
}

func NewNFSActivity() *NFSActivity {
	return &NFSActivity{
		now:     time.Now,
		rings:   map[string]*nfsRing{},
		mounts:  map[uint64]struct{}{},
		current: map[string]int{},
	}
}

// Poll reads the mount table and counts the new NFS mounts.
func (a *NFSActivity) Poll(at time.Time) []string {
	parts, err := partitions()
	a.mu.Lock()
	if err != nil {
		a.errs = []string{"nfs_mounts: " + err.Error()}
		a.mu.Unlock()
		return a.Errs()
	}
	a.errs = nil
	a.mu.Unlock()
	a.ObserveMounts(parts, at)
	return nil
}

// Errs gives the error lines of the last Poll.
func (a *NFSActivity) Errs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.errs...)
}

func nfsMountHash(p disk.PartitionStat) uint64 {
	h := fnv.New64a()
	io.WriteString(h, p.Device)
	h.Write([]byte{0})
	io.WriteString(h, p.Mountpoint)
	return h.Sum64()
}

// ObserveMounts adds one mount for each NFS entry that is new since the
// last call. The first call sets the base only.
func (a *NFSActivity) ObserveMounts(parts []disk.PartitionStat, at time.Time) {
	set := map[uint64]struct{}{}
	current := map[string]int{}
	added := map[string]int{}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range parts {
		src, ok := nfsSource(p.Device, p.Fstype)
		if !ok {
			continue
		}
		h := nfsMountHash(p)
		set[h] = struct{}{}
		current[src]++
		if _, seen := a.mounts[h]; a.haveBase && !seen {
			added[src]++
		}
	}
	minute := at.Unix() / 60
	for src, n := range added {
		a.ring(src).add(minute, nfsCount{Mounts: n})
	}
	if a.start == 0 {
		a.start = minute
	}
	a.mounts, a.current, a.haveBase = set, current, true
}

func (a *NFSActivity) ring(src string) *nfsRing {
	r := a.rings[src]
	if r == nil {
		r = &nfsRing{}
		a.rings[src] = r
	}
	return r
}

// Watch polls the mount table every every until ctx ends.
func (a *NFSActivity) Watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.Poll(a.now())
		}
	}
}

type nfsLogLine struct {
	Timestamp string `json:"timestamp"`
	Message   string `json:"eventMessage"`
}

// nfsLogTimeLayout is the timestamp of `log --style ndjson`.
const nfsLogTimeLayout = "2006-01-02 15:04:05.999999-0700"

// parseLogLine reads the time and the message of one ndjson line. The time
// is zero when it does not parse.
func parseLogLine(line []byte) (time.Time, string, bool) {
	var l nfsLogLine
	if err := json.Unmarshal(line, &l); err != nil || l.Message == "" {
		return time.Time{}, "", false
	}
	ts, _ := time.Parse(nfsLogTimeLayout, l.Timestamp)
	return ts, l.Message, true
}

var (
	logMirrorMount   = []byte("mirror mount")
	logNotResponding = []byte("not responding")
)

// ObserveLog counts one ndjson line of the kernel log. It skips lines of
// no interest before it decodes them.
func (a *NFSActivity) ObserveLog(line []byte) {
	if !bytes.Contains(line, logMirrorMount) && !bytes.Contains(line, logNotResponding) {
		return
	}
	ts, msg, ok := parseLogLine(line)
	if !ok {
		return
	}
	ev, ok := parseNFSLog(msg)
	if !ok {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ts.IsZero() {
		ts = a.now()
	}
	if !a.eventAt.IsZero() && !ts.After(a.eventAt) {
		return
	}
	var c nfsCount
	switch ev.kind {
	case nfsMountFailed:
		c.Mounts = 1
	case nfsReset:
		c.Mounts, c.Resets = 1, 1
	case nfsNotResponding:
		c.NotResp = 1
	}
	a.ring(ev.source).add(ts.Unix()/60, c)
}

// SetLogRunning tells that the log reader runs or has stopped.
func (a *NFSActivity) SetLogRunning(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logRunning = on
	if !on {
		a.logSeen = a.now()
	}
}

// LogDue tells if a log read is due in --once mode, at most one in each
// minute. It gives the start time of the read, and counts the try.
func (a *NFSActivity) LogDue(at time.Time) (time.Time, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := at.Sub(a.tried); !a.tried.IsZero() && d >= 0 && d < nfsLogEvery {
		return time.Time{}, false
	}
	a.tried = at
	since := at.Add(-nfsStateAge)
	if a.logSeen.After(since) {
		since = a.logSeen.Add(-nfsLogOverlap)
	}
	return since, true
}

// LogDone records a log read that began at since and ended with a line at
// last. A read that failed keeps the lines that it counted, but does not
// count as a read.
func (a *NFSActivity) LogDone(since, last time.Time, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if last.After(a.eventAt) {
		a.eventAt = last
	}
	if !ok {
		return
	}
	a.logSeen = a.tried
	if m := since.Unix() / 60; a.start == 0 || m < a.start {
		a.start = m
	}
}

// Info gives the rates of the last 10 full minutes. It gives nil when the
// window has no NFS mount, no event and no log reader.
func (a *NFSActivity) Info(at time.Time) *schema.NFSInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := at.Unix() / 60
	rows := map[string]*schema.NFSSource{}
	for src := range a.current {
		rows[src] = &schema.NFSSource{Source: src}
	}
	for src, r := range a.rings {
		c := r.sum(cur)
		if c.zero() {
			if r.stale(cur) {
				delete(a.rings, src)
			}
			continue
		}
		row := rows[src]
		if row == nil {
			row = &schema.NFSSource{Source: src}
			rows[src] = row
		}
		row.MountsPerH = c.Mounts * nfsRateFactor
		row.ResetsPerH = c.Resets * nfsRateFactor
		row.NotRespondingPerH = c.NotResp * nfsRateFactor
	}
	logOn := a.logRunning || (!a.logSeen.IsZero() && at.Sub(a.logSeen) <= nfsStateAge)
	if len(rows) == 0 && !logOn {
		return nil
	}
	info := &schema.NFSInfo{Log: logOn}
	if a.start != 0 {
		info.WindowS = int(min(max(cur-a.start, 0), nfsWindowMin)) * 60
	}
	for _, r := range rows {
		info.Sources = append(info.Sources, *r)
	}
	sort.Slice(info.Sources, func(i, j int) bool { return info.Sources[i].Source < info.Sources[j].Source })
	return info
}

type nfsFile struct {
	V       int                    `json:"v"`
	SavedMs int64                  `json:"saved_ms"`
	Start   int64                  `json:"start"`
	Base    bool                   `json:"base"`
	Mounts  []string               `json:"mounts,omitempty"`
	TriedMs int64                  `json:"tried_ms,omitempty"`
	LogMs   int64                  `json:"log_seen_ms,omitempty"`
	EventMs int64                  `json:"event_ms,omitempty"`
	Sources map[string][]nfsBucket `json:"sources,omitempty"`
}

func msOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func timeOf(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// Save writes the state for the next --once run. It holds the counts, the
// hashes of the mounts and the log times. It holds no path.
func (a *NFSActivity) Save(w io.Writer) error {
	a.mu.Lock()
	f := nfsFile{
		V: nfsStateV, SavedMs: a.now().UnixMilli(), Start: a.start, Base: a.haveBase,
		TriedMs: msOf(a.tried), LogMs: msOf(a.logSeen), EventMs: msOf(a.eventAt),
		Sources: map[string][]nfsBucket{},
	}
	for h := range a.mounts {
		f.Mounts = append(f.Mounts, strconv.FormatUint(h, 16))
	}
	sort.Strings(f.Mounts)
	for src, r := range a.rings {
		for _, b := range r {
			if b.Min != 0 && !b.zero() {
				f.Sources[src] = append(f.Sources[src], b)
			}
		}
	}
	a.mu.Unlock()
	return json.NewEncoder(w).Encode(f)
}

// Load reads the state of Save. A state older than 10 min, or of another
// version, gives no base: the next mount read sets it again.
func (a *NFSActivity) Load(r io.Reader, at time.Time) error {
	var f nfsFile
	if err := json.NewDecoder(r).Decode(&f); err != nil {
		return fmt.Errorf("nfs state: %w", err)
	}
	if f.V != nfsStateV || at.Sub(timeOf(f.SavedMs)) > nfsStateAge {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.start, a.haveBase = f.Start, f.Base
	a.tried, a.logSeen, a.eventAt = timeOf(f.TriedMs), timeOf(f.LogMs), timeOf(f.EventMs)
	a.mounts = map[uint64]struct{}{}
	for _, s := range f.Mounts {
		if h, err := strconv.ParseUint(s, 16, 64); err == nil {
			a.mounts[h] = struct{}{}
		}
	}
	for src, bs := range f.Sources {
		for _, b := range bs {
			a.ring(src).add(b.Min, b.nfsCount)
		}
	}
	return nil
}

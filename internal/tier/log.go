package tier

import (
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// timeoutWindow is how long a timeout counts in SamplerInfo.
const timeoutWindow = 10 * time.Minute

type timeoutAt struct {
	name string
	at   time.Time
}

// Log keeps the last run of each collector and the recent timeouts.
type Log struct {
	mu       sync.Mutex
	runs     map[string]schema.CollectorRun
	timeouts []timeoutAt
}

func NewLog() *Log {
	return &Log{runs: map[string]schema.CollectorRun{}}
}

// Record saves the last run of a collector. A timeout, busy or off result
// keeps the last_ts of the last value.
func (l *Log) Record(name string, tier int, took time.Duration, result string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run := schema.CollectorRun{Name: name, Tier: tier, TookMs: took.Milliseconds(), Result: result}
	if result == schema.RunOK || result == schema.RunError {
		run.LastTS = schema.FormatTS(at)
	} else {
		run.LastTS = l.runs[name].LastTS
	}
	l.runs[name] = run
	if result == schema.RunTimeout {
		l.timeouts = append(l.timeouts, timeoutAt{name, at})
	}
}

// RecordResult saves the outcome of one Get of a runner.
func RecordResult[T any](l *Log, name string, tier int, res Result[T], now time.Time) {
	switch {
	case res.Skip != nil:
		l.Record(name, tier, res.Waited, res.Skip.Reason, now)
	case len(res.Errs) > 0:
		l.Record(name, tier, res.Took, schema.RunError, res.At)
	default:
		l.Record(name, tier, res.Took, schema.RunOK, res.At)
	}
}

// Info returns the sampler health. It drops the timeouts older than 10 min.
func (l *Log) Info(now time.Time, sampleTook time.Duration) schema.SamplerInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timeouts = slices.DeleteFunc(l.timeouts, func(t timeoutAt) bool {
		return now.Sub(t.at) > timeoutWindow
	})
	info := schema.SamplerInfo{SampleMs: sampleTook.Milliseconds(), Timeouts10m: len(l.timeouts)}
	for _, t := range l.timeouts {
		if !slices.Contains(info.TimeoutCollectors, t.name) {
			info.TimeoutCollectors = append(info.TimeoutCollectors, t.name)
		}
	}
	sort.Strings(info.TimeoutCollectors)
	for _, r := range l.runs {
		info.Collectors = append(info.Collectors, r)
	}
	sort.Slice(info.Collectors, func(i, j int) bool {
		a, b := info.Collectors[i], info.Collectors[j]
		if a.Tier != b.Tier {
			return a.Tier < b.Tier
		}
		return a.Name < b.Name
	})
	return info
}

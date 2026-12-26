package proctree

import "testing"

func TestParseProcStat(t *testing.T) {
	const tail = " 4194560 1 0 0 0 1 2 0 0 20 0 1 0 5000 1 1 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	// starttime 5000 ticks = 50 s after boot.
	const start = 1000*1000 + 50*1000
	for _, c := range []struct {
		line string
		want Entry
	}{
		{"4242 (bash) S 4000 4242 4242 34816 4242" + tail, Entry{Name: "bash", PPID: 4000, TTY: "pts/0", StartMS: start}},
		{"7 (a b) c)d) S 3 7 7 0 -1" + tail, Entry{Name: "a b) c)d", PPID: 3, StartMS: start}},
		{"44 (a (weird) name) R 7 44 44 0 -1" + tail, Entry{Name: "a (weird) name", PPID: 7, StartMS: start}},
		{"43 (oom_tripwire) Z 2661215 1 1 0 -1" + tail, Entry{Name: "oom_tripwire", PPID: 2661215, StartMS: start, Zombie: true}},
	} {
		if e, ok := parseProcStat([]byte(c.line), 1000); !ok || e != c.want {
			t.Errorf("%q: got %+v, %v, want %+v", c.line, e, ok, c.want)
		}
	}
	if _, ok := parseProcStat([]byte("garbage"), 1000); ok {
		t.Error("garbage should not parse")
	}
}

func TestTTYName(t *testing.T) {
	for nr, want := range map[uint64]string{0: "", 34816: "pts/0", 34819: "pts/3", 1025: "tty1", 1: ""} {
		if got := ttyName(nr); got != want {
			t.Errorf("ttyName(%d) = %q, want %q", nr, got, want)
		}
	}
}

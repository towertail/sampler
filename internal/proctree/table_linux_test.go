package proctree

import "testing"

func TestParseProcStatTTY(t *testing.T) {
	line := "4242 (bash) S 4000 4242 4242 34816 4242 4194560 1500 0 0 0 1 2 0 0 20 0 1 0 5000 12345678 900 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	e, ok := parseProcStat([]byte(line), 1000)
	if !ok {
		t.Fatal("parse failed")
	}
	if e.TTY != "pts/0" || e.Name != "bash" || e.PPID != 4000 {
		t.Errorf("got %+v", e)
	}
	// starttime 5000 ticks = 50 s after boot.
	if want := int64(1000*1000 + 50*1000); e.StartMS != want {
		t.Errorf("StartMS = %d, want %d", e.StartMS, want)
	}
}

func TestParseProcStatOddComm(t *testing.T) {
	line := "7 (a b) c)d) S 3 7 7 0 -1 4194560 1 0 0 0 1 2 0 0 20 0 1 0 100 1 1 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n"
	e, ok := parseProcStat([]byte(line), 0)
	if !ok {
		t.Fatal("parse failed")
	}
	if e.Name != "a b) c)d" {
		t.Errorf("Name = %q", e.Name)
	}
	if e.PPID != 3 || e.TTY != "" {
		t.Errorf("got %+v", e)
	}
}

func TestTTYName(t *testing.T) {
	for nr, want := range map[uint64]string{0: "", 34816: "pts/0", 34819: "pts/3", 1025: "tty1", 1: ""} {
		if got := ttyName(nr); got != want {
			t.Errorf("ttyName(%d) = %q, want %q", nr, got, want)
		}
	}
}

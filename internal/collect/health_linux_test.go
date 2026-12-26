package collect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadPSI(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cpu", "some avg10=12.50 avg60=3.00 avg300=1.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n")
	write("memory", "some avg10=4.20 avg60=1.00 avg300=0.00 total=1\nfull avg10=1.10 avg60=0.00 avg300=0.00 total=1\n")
	write("io", "some avg10=30.00 avg60=0.00 avg300=0.00 total=1\nfull avg10=15.00 avg60=0.00 avg300=0.00 total=1\n")
	p := readPSI(dir)
	if p == nil {
		t.Fatal("nil PSI")
	}
	if p.CPUSome != 12.5 || p.MemSome != 4.2 || p.MemFull != 1.1 || p.IOSome != 30 || p.IOFull != 15 {
		t.Errorf("got %+v", *p)
	}
	if readPSI(filepath.Join(dir, "missing")) != nil {
		t.Error("missing dir should return nil")
	}
}

package attrib

import (
	"encoding/binary"
	"testing"
)

func TestProcArgsEnv(t *testing.T) {
	blob := binary.NativeEndian.AppendUint32(nil, 2)
	blob = append(blob, "/bin/sleep\x00\x00\x00\x00"...)
	blob = append(blob, "sleep\x0030\x00"...)
	blob = append(blob, "A=1\x00B=2\x00"...)
	got := procArgsEnv(blob)
	if string(got) != "A=1\x00B=2\x00" {
		t.Errorf("procArgsEnv = %q", got)
	}
	if procArgsEnv([]byte{1, 0}) != nil || procArgsEnv(blob[:8]) != nil {
		t.Error("a short blob must give nil")
	}
}

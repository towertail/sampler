package attrib

import (
	"os"
	"testing"
)

// The test process tables are unix tables, so the tests use the unix shell rule on all OSes.
func TestMain(m *testing.M) {
	shellGOOS = "linux"
	os.Exit(m.Run())
}

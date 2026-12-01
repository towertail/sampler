package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentJSONOmit(t *testing.T) {
	b, err := json.Marshal(AgentItem{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, k := range []string{"parent_pid", "session", "drivers", "cwd", "repo", "top"} {
		if strings.Contains(s, `"`+k+`"`) {
			t.Errorf("empty item has %q: %s", k, s)
		}
	}
	if !strings.Contains(s, `"headless":false`) {
		t.Errorf("headless:false is missing: %s", s)
	}
}

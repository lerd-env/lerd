package cli

import "testing"

func TestServingLabel(t *testing.T) {
	if got := servingLabel("custom container", 3000, false); got != "custom container · port 3000" {
		t.Errorf("plain HTTP app: got %q", got)
	}
	if got := servingLabel("custom container", 3000, true); got != "custom container · port 3000 (app serves HTTPS)" {
		t.Errorf("container.ssl: got %q", got)
	}
	if got := servingLabel("host proxy", 5173, true); got != "host proxy · port 5173 (app serves HTTPS)" {
		t.Errorf("proxy.ssl: got %q", got)
	}
}

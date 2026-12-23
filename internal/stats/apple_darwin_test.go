//go:build darwin

package stats

import "testing"

func TestParseAppleStatsMakesHostRows(t *testing.T) {
	out := `[{"id":"lerd-mysql","cpuUtilization":0.02,"memoryUsageBytes":524288000},{"id":"lerd-redis","cpuUtilization":0,"memoryUsageBytes":49041408}]`
	rows, err := parseAppleStats([]byte(out), 48<<30)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
	r := rows[0]
	if r.Name != "lerd-mysql" || r.MemBytes != 524288000 || r.InVM || r.MemLimit != 48<<30 || r.CPUPercent != 2 {
		t.Errorf("mysql row = %+v, want a host row of 500 MB at 2%% CPU", r)
	}
}

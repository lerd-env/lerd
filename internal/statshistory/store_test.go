package statshistory

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/stats"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "stats-history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func snap(at time.Time, rows ...stats.ContainerStat) stats.Snapshot {
	return stats.Snapshot{Containers: rows, UpdatedAt: at, Available: true, HostMemBytes: 16 << 30}
}

func row(name, kind, site string, mem int64, cpu float64) stats.ContainerStat {
	return stats.ContainerStat{Name: name, Kind: kind, Site: site, MemBytes: mem, CPUPercent: cpu}
}

func add(t *testing.T, s *Store, sn stats.Snapshot) {
	t.Helper()
	if err := s.Add(sn); err != nil {
		t.Fatal(err)
	}
}

func rangeOf(t *testing.T, s *Store, from, to time.Time, hidden map[string]bool) History {
	t.Helper()
	h, err := s.Range(from, to, hidden)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// byName reads a point's rows back by series name, so a test does not depend on
// the order series were first seen in.
func byName(h History, p Point) map[string]Row {
	out := map[string]Row{}
	for _, r := range p.Rows {
		out[h.Series[r.Series].Name] = r
	}
	return out
}

func TestRangeKeepsEachRowWithWhatItIs(t *testing.T) {
	s := open(t)
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	w := row("lerd-queue-acme", stats.KindWorker, "acme", 100<<20, 2)
	w.Worker, w.Worktree = "queue", "feat-x"
	vm := row("podman-machine", stats.KindVM, "", 3<<30, 5)
	in := row("lerd-mysql", stats.KindService, "", 500<<20, 1)
	in.InVM = true
	add(t, s, snap(t0, w, vm, in))

	h := rangeOf(t, s, t0.Add(-time.Hour), t0.Add(time.Minute), nil)
	if len(h.Points) != 1 {
		t.Fatalf("points = %d, want 1", len(h.Points))
	}
	got := byName(h, h.Points[0])
	if got["lerd-mysql"].MemBytes != 500<<20 || got["lerd-queue-acme"].CPUPercent != 2 {
		t.Errorf("rows lost their figures: %+v", got)
	}
	for _, se := range h.Series {
		switch se.Name {
		case "lerd-queue-acme":
			if se.Kind != stats.KindWorker || se.Site != "acme" || se.Worker != "queue" || se.Worktree != "feat-x" {
				t.Errorf("worker series = %+v", se)
			}
		case "lerd-mysql":
			if !se.InVM || se.Kind != stats.KindService {
				t.Errorf("in-VM service series = %+v", se)
			}
		}
	}
	if p := h.Points[0]; p.HostMemBytes != 16<<30 {
		t.Errorf("host memory = %d", p.HostMemBytes)
	}
}

// A week of minutes is too many points to draw, so a long range is averaged into
// buckets, and a row missing from some samples in a bucket counts as zero for
// them rather than reading as if it ran the whole time.
func TestRangeAveragesALongWindowIntoBuckets(t *testing.T) {
	s := open(t)
	to := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	from := to.Add(-7 * 24 * time.Hour)
	for at := from; at.Before(to); at = at.Add(Interval) {
		rows := []stats.ContainerStat{row("lerd-redis", stats.KindService, "", 100, 1)}
		if at.Minute()%2 == 0 {
			rows = append(rows, row("lerd-vite-acme", stats.KindWorker, "acme", 200, 4))
		}
		add(t, s, snap(at, rows...))
	}

	h := rangeOf(t, s, from, to, nil)
	if len(h.Points) > MaxPoints || len(h.Points) < MaxPoints-2 {
		t.Fatalf("points = %d, want about %d", len(h.Points), MaxPoints)
	}
	if h.StepMillis < (7 * 24 * time.Hour / MaxPoints).Milliseconds() {
		t.Errorf("step = %dms, too fine for a week", h.StepMillis)
	}
	got := byName(h, h.Points[len(h.Points)/2])
	if r := got["lerd-redis"]; r.MemBytes != 100 || r.CPUPercent != 1 {
		t.Errorf("a steady row should average to itself, got %+v", r)
	}
	// Every other minute is not exactly half of a bucket an odd number of minutes wide.
	if r := got["lerd-vite-acme"]; r.MemBytes < 97 || r.MemBytes > 103 || r.CPUPercent < 1.95 || r.CPUPercent > 2.05 {
		t.Errorf("a row present half the time should average to half, got %+v", r)
	}
}

// Buckets start on a multiple of the step, so a chart polled again a minute later
// keeps its points where they were instead of every bucket shifting.
func TestRangeBucketsDoNotShiftBetweenPolls(t *testing.T) {
	s := open(t)
	to := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for at := to.Add(-24 * time.Hour); at.Before(to); at = at.Add(Interval) {
		add(t, s, snap(at, row("lerd-redis", stats.KindService, "", 100, 1)))
	}
	a := rangeOf(t, s, to.Add(-24*time.Hour), to, nil)
	b := rangeOf(t, s, to.Add(-24*time.Hour+time.Minute), to.Add(time.Minute), nil)
	seen := map[int64]bool{}
	for _, p := range a.Points {
		seen[p.At] = true
	}
	for _, p := range b.Points[:len(b.Points)-1] {
		if !seen[p.At] {
			t.Fatalf("bucket %d moved between polls a minute apart", p.At)
		}
	}
}

// While lerd was off there are no samples, so the range has a gap there rather
// than points the chart would draw a line across.
func TestRangeLeavesAGapWhereNothingWasSampled(t *testing.T) {
	s := open(t)
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	add(t, s, snap(t0, row("lerd-redis", stats.KindService, "", 100, 1)))
	add(t, s, snap(t0.Add(30*time.Minute), row("lerd-redis", stats.KindService, "", 100, 1)))

	h := rangeOf(t, s, t0, t0.Add(time.Hour), nil)
	if len(h.Points) != 2 {
		t.Fatalf("points = %d, want only the two sampled minutes", len(h.Points))
	}
}

func TestRangeHidesSitesKeptPrivateWhileStreaming(t *testing.T) {
	s := open(t)
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	add(t, s, snap(t0,
		row("lerd-queue-secret", stats.KindWorker, "secret", 100, 1),
		row("lerd-redis", stats.KindService, "", 100, 1)))

	h := rangeOf(t, s, t0, t0.Add(time.Minute), map[string]bool{"secret": true})
	for _, se := range h.Series {
		if se.Site == "secret" {
			t.Fatalf("a hidden site's series was served: %+v", h.Series)
		}
	}
	if got := byName(h, h.Points[0]); len(got) != 1 {
		t.Errorf("rows = %+v, want only redis", got)
	}
}

func TestAddPrunesWhatIsOlderThanRetention(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	add(t, s, snap(now.Add(-Retention-time.Hour), row("lerd-gone", stats.KindService, "", 1, 1)))
	add(t, s, snap(now, row("lerd-redis", stats.KindService, "", 1, 1)))

	h := rangeOf(t, s, now.Add(-2*Retention), now.Add(time.Minute), nil)
	if len(h.Points) != 1 {
		t.Fatalf("points = %d, want the old sample pruned", len(h.Points))
	}
	if len(h.Series) != 1 || h.Series[0].Name != "lerd-redis" {
		t.Errorf("series = %+v, want the pruned row's series gone too", h.Series)
	}
}

// Storing a reading twice would double that minute.
func TestAddIgnoresTheSameSnapshotTwice(t *testing.T) {
	s := open(t)
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	sn := snap(t0, row("lerd-redis", stats.KindService, "", 100, 1))
	add(t, s, sn)
	add(t, s, sn)

	h := rangeOf(t, s, t0, t0.Add(time.Minute), nil)
	if len(h.Points) != 1 || byName(h, h.Points[0])["lerd-redis"].MemBytes != 100 {
		t.Errorf("points = %+v", h.Points)
	}
}

// A write that fails after a new series was stored rolls that series back, so its
// id must not outlive the rollback, or the next samples would point at nothing.
func TestAddForgetsASeriesItsFailedWriteRolledBack(t *testing.T) {
	s := open(t)
	if _, err := s.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON points WHEN NEW.mem < 0 BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	vite := row("lerd-vite-acme", stats.KindWorker, "acme", 100, 1)
	broken := row("lerd-redis", stats.KindService, "", -1, 1)
	if err := s.Add(snap(t0, vite, broken)); err == nil {
		t.Fatal("the failing write was not reported")
	}
	if _, err := s.db.Exec(`DROP TRIGGER fail`); err != nil {
		t.Fatal(err)
	}
	add(t, s, snap(t0.Add(Interval), vite))

	h := rangeOf(t, s, t0, t0.Add(time.Hour), nil)
	if len(h.Points) != 1 || byName(h, h.Points[0])["lerd-vite-acme"].MemBytes != 100 {
		t.Errorf("the sample after the failed write lost its row: %+v %+v", h.Series, h.Points)
	}
}

func TestRangeIsEmptyNotNilWithNoHistory(t *testing.T) {
	s := open(t)
	now := time.Now()
	h := rangeOf(t, s, now.Add(-time.Hour), now, nil)
	if h.Points == nil || h.Series == nil {
		t.Errorf("empty history should serialise as empty lists, got %+v", h)
	}
}

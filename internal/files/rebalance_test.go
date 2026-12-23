package files

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/provider/providertest"
)

func TestPickToFree(t *testing.T) {
	sized := func(sizes ...int64) []fileRecord {
		files := make([]fileRecord, len(sizes))
		for i, size := range sizes {
			files[i].ID = uuid.New()
			files[i].Size = size
		}
		return files
	}
	total := func(files []fileRecord) (sum int64) {
		for _, f := range files {
			sum += f.Size
		}
		return sum
	}
	cases := []struct {
		name  string
		sizes []int64
		need  int64
		want  int64
	}{
		{"the largest that fit", []int64{300, 100, 50, 20}, 150, 150},
		{"one bigger file when the small ones aren't enough", []int64{300, 200, 10}, 150, 200},
		{"what came before the bigger file, but not after", []int64{100, 60, 10}, 150, 160},
		{"everything when it can't cover it", []int64{10, 20}, 100, 30},
		{"nothing when nothing's needed", []int64{10, 20}, 0, 0},
		{"empty files don't help", []int64{0, 0, 40}, 30, 40},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := total(pickToFree(sized(c.sizes...), c.need)); got != c.want {
				t.Errorf("picked %d bytes, want %d", got, c.want)
			}
		})
	}
}

// rebalanceSetup is a user with a full account at 95% (500 used outside Tributary, and
// files of 300, 100 and 50, of a 1000 limit) and an empty one.
type rebalanceSetup struct {
	*uploadFixture
	owner               uuid.UUID
	full, empty         uuid.UUID
	fullFake, emptyFake *providertest.Fake
}

func TestRebalance(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	setup := func(t *testing.T, on bool) rebalanceSetup {
		t.Helper()
		s := rebalanceSetup{uploadFixture: newUploadFixture(t, pool)}
		s.owner = s.uploadFixture.user(t)
		fullEmail, emptyEmail := uuid.NewString()+"@example.org", uuid.NewString()+"@example.org"
		s.full = s.link(t, s.owner, fullEmail, 1000)
		s.fullFake = s.account(fullEmail)
		s.fullFake.ExtraUsed = 500
		for _, size := range []int{300, 100, 50} {
			s.putIn(t, s.owner, s.full, nil, uuid.NewString(), strings.Repeat("x", size))
		}
		s.empty = s.link(t, s.owner, emptyEmail, 1000)
		s.emptyFake = s.account(emptyEmail)
		if on {
			if _, err := s.storage.SetRebalance(ctx, s.owner, true, "203.0.113.7"); err != nil {
				t.Fatalf("SetRebalance: %v", err)
			}
		}
		return s
	}
	rebalance := func(t *testing.T, s rebalanceSetup) RebalanceRun {
		t.Helper()
		run, err := s.service.Rebalance(ctx)
		if err != nil {
			t.Fatalf("Rebalance: %v", err)
		}
		if len(run.Failures) > 0 {
			t.Fatalf("failures: %v", run.Failures)
		}
		return run
	}
	queued := func(t *testing.T, s rebalanceSetup) (count, bytes int) {
		t.Helper()
		err := pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM file_transfers WHERE user_id = $1 AND target_connection_id = $2`,
			s.owner, s.empty).Scan(&count, &bytes)
		if err != nil {
			t.Fatalf("count transfers: %v", err)
		}
		return count, bytes
	}

	t.Run("a full account moves just enough to get under 80%", func(t *testing.T) {
		s := setup(t, true)
		rebalance(t, s)
		// 950 used, 800 wanted: the 100 and the 50, not the 300.
		if count, bytes := queued(t, s); count != 2 || bytes != 150 {
			t.Errorf("queued %d files, %d bytes; want 2 and 150", count, bytes)
		}
		if n := s.count(t, `SELECT count(*) FROM audit_events WHERE actor_id = $1 AND action = 'storage.rebalanced'`, s.owner); n != 1 {
			t.Errorf("audit events = %d", n)
		}
	})

	t.Run("a second run doesn't queue more", func(t *testing.T) {
		s := setup(t, true)
		rebalance(t, s)
		if run := rebalance(t, s); run.Queued != 0 {
			t.Errorf("second run queued %d", run.Queued)
		}
		if count, _ := queued(t, s); count != 2 {
			t.Errorf("queued %d files", count)
		}
	})

	t.Run("off, nothing moves", func(t *testing.T) {
		s := setup(t, false)
		rebalance(t, s)
		if count, _ := queued(t, s); count != 0 {
			t.Errorf("queued %d files", count)
		}
	})

	t.Run("no account is filled past 80%", func(t *testing.T) {
		s := setup(t, true)
		// 750 of 1000 used: room for the 50 under 80%, not the 100 as well.
		s.emptyFake.ExtraUsed = 750
		rebalance(t, s)
		if count, bytes := queued(t, s); count != 1 || bytes != 50 {
			t.Errorf("queued %d files, %d bytes; want 1 and 50", count, bytes)
		}
	})

	t.Run("an account under 90% is left alone", func(t *testing.T) {
		s := setup(t, true)
		s.fullFake.ExtraUsed = 400 // 850 of 1000.
		rebalance(t, s)
		if count, _ := queued(t, s); count != 0 {
			t.Errorf("queued %d files", count)
		}
	})

	t.Run("changing the mode keeps the switch", func(t *testing.T) {
		s := setup(t, true)
		routing, err := s.storage.SetRouting(ctx, s.owner, "round_robin", nil, "203.0.113.7")
		if err != nil {
			t.Fatalf("SetRouting: %v", err)
		}
		if !routing.Rebalance {
			t.Error("changing the mode turned rebalancing off")
		}
	})
}

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/version"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"0.3.1", "0.3.0", true},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.99", true},
		{"0.3.0", "0.3.0", false},
		{"0.2.9", "0.3.0", false},
		{"0.4.0", "dev", false},
		{"0.4.0-rc1", "0.3.0", false},
		{"0.4", "0.3.0", false},
	}
	for _, c := range cases {
		if got := newer(c.latest, c.current); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestGitHubReleases(t *testing.T) {
	ctx := context.Background()
	serve := func(t *testing.T, status int, body string) (*GitHubReleases, *atomic.Int32) {
		t.Helper()
		var asked atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			if r.Header.Get("User-Agent") == "" {
				t.Error("no User-Agent, which GitHub requires")
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		return &GitHubReleases{client: server.Client(), url: server.URL}, &asked
	}

	t.Run("asks once a day", func(t *testing.T) {
		releases, asked := serve(t, http.StatusOK, `{"tag_name": "v0.3.1", "html_url": "https://github.com/swayam5342/tributary/releases/tag/v0.3.1"}`)
		for range 3 {
			got, err := releases.Latest(ctx)
			if err != nil {
				t.Fatalf("Latest: %v", err)
			}
			if got.Version != "0.3.1" || got.URL != "https://github.com/swayam5342/tributary/releases/tag/v0.3.1" {
				t.Errorf("release = %+v", got)
			}
		}
		if asked.Load() != 1 {
			t.Errorf("asked %d times, want 1", asked.Load())
		}
		releases.checkedAt = time.Now().Add(-releaseCheckWait)
		if _, err := releases.Latest(ctx); err != nil || asked.Load() != 2 {
			t.Errorf("after a day: err = %v, asked %d times", err, asked.Load())
		}
	})

	t.Run("a failure is remembered for an hour", func(t *testing.T) {
		releases, asked := serve(t, http.StatusForbidden, `{"message": "rate limited"}`)
		for range 2 {
			if _, err := releases.Latest(ctx); err == nil {
				t.Error("error = nil")
			}
		}
		if asked.Load() != 1 {
			t.Errorf("asked %d times, want 1", asked.Load())
		}
		releases.checkedAt = time.Now().Add(-releaseRetryWait)
		_, _ = releases.Latest(ctx)
		if asked.Load() != 2 {
			t.Errorf("after an hour: asked %d times, want 2", asked.Load())
		}
	})

	t.Run("an address that isn't GitHub's is refused", func(t *testing.T) {
		releases, _ := serve(t, http.StatusOK, `{"tag_name": "v9.0.0", "html_url": "https://example.com/phish"}`)
		if _, err := releases.Latest(ctx); err == nil {
			t.Error("error = nil")
		}
	})

	t.Run("a tag that isn't a plain version is refused", func(t *testing.T) {
		releases, _ := serve(t, http.StatusOK, `{"tag_name": "nightly", "html_url": "https://github.com/swayam5342/tributary/releases/tag/nightly"}`)
		if _, err := releases.Latest(ctx); err == nil {
			t.Error("error = nil")
		}
	})
}

type fakeReleases struct {
	release Release
	err     error
	asked   int
}

func (f *fakeReleases) Latest(context.Context) (Release, error) {
	f.asked++
	return f.release, f.err
}

func TestStatusUpdate(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	store := NewStore(pool)
	before := version.Version
	t.Cleanup(func() { version.Version = before })
	version.Version = "0.3.0"

	t.Run("a newer release is shown", func(t *testing.T) {
		releases := &fakeReleases{release: Release{Version: "0.3.1", URL: "https://github.com/x"}}
		got, err := NewService(store, fakeHealth{}, nil, releases).Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if got.Update == nil || got.Update.Version != "0.3.1" {
			t.Errorf("update = %+v", got.Update)
		}
	})

	t.Run("the same release isn't", func(t *testing.T) {
		releases := &fakeReleases{release: Release{Version: "0.3.0", URL: "https://github.com/x"}}
		got, err := NewService(store, fakeHealth{}, nil, releases).Status(ctx)
		if err != nil || got.Update != nil {
			t.Errorf("update = %+v, err = %v", got.Update, err)
		}
	})

	t.Run("GitHub failing doesn't stop the page", func(t *testing.T) {
		releases := &fakeReleases{err: errors.New("offline")}
		got, err := NewService(store, fakeHealth{}, nil, releases).Status(ctx)
		if err != nil || got.Update != nil || got.UpdateErr == nil {
			t.Errorf("status = %+v, err = %v", got, err)
		}
	})

	t.Run("a dev build doesn't ask", func(t *testing.T) {
		version.Version = "dev"
		t.Cleanup(func() { version.Version = "0.3.0" })
		releases := &fakeReleases{release: Release{Version: "9.0.0"}}
		got, err := NewService(store, fakeHealth{}, nil, releases).Status(ctx)
		if err != nil || got.Update != nil || releases.asked != 0 {
			t.Errorf("update = %+v, asked %d, err = %v", got.Update, releases.asked, err)
		}
	})

	t.Run("turned off, it doesn't ask", func(t *testing.T) {
		var actor uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ('a@example.org') RETURNING id`).Scan(&actor); err != nil {
			t.Fatalf("create user: %v", err)
		}
		releases := &fakeReleases{release: Release{Version: "9.0.0"}}
		service := NewService(store, fakeHealth{}, nil, releases)
		off := false
		settings, err := service.UpdateSettings(ctx, actor, "203.0.113.7", Update{UpdateCheck: &off})
		if err != nil || settings.UpdateCheck {
			t.Fatalf("UpdateSettings = %+v, %v", settings, err)
		}
		got, err := service.Status(ctx)
		if err != nil || got.Update != nil || releases.asked != 0 {
			t.Errorf("update = %+v, asked %d, err = %v", got.Update, releases.asked, err)
		}
	})
}

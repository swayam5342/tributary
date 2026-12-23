package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	latestReleaseURL = "https://api.github.com/repos/swayam5342/tributary/releases/latest"
	releaseCheckWait = 24 * time.Hour
	// A failure is tried again sooner, but not on every visit to the status page.
	releaseRetryWait = time.Hour
	releaseTimeout   = 5 * time.Second
)

// Release is a published version of Tributary.
type Release struct {
	Version string
	URL     string
}

// ReleaseSource says what the latest release is.
type ReleaseSource interface {
	Latest(ctx context.Context) (Release, error)
}

// GitHubReleases asks GitHub for the latest release, at most once a day, and remembers
// the answer in memory.
type GitHubReleases struct {
	client *http.Client
	url    string

	mu        sync.Mutex
	checkedAt time.Time
	latest    Release
	err       error
}

// NewGitHubReleases returns a source that asks Tributary's GitHub repo.
func NewGitHubReleases() *GitHubReleases {
	return &GitHubReleases{client: &http.Client{Timeout: releaseTimeout}, url: latestReleaseURL}
}

// Latest returns the latest release, asking GitHub when the last answer is old enough.
func (g *GitHubReleases) Latest(ctx context.Context) (Release, error) {
	// Only the admin's status page asks, so holding the lock across the request just
	// makes a second tab wait instead of asking twice.
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := releaseCheckWait
	if g.err != nil {
		wait = releaseRetryWait
	}
	if !g.checkedAt.IsZero() && time.Since(g.checkedAt) < wait {
		return g.latest, g.err
	}
	// A closed tab shouldn't count as GitHub failing for the next hour.
	g.latest, g.err = g.fetch(context.WithoutCancel(ctx))
	g.checkedAt = time.Now()
	return g.latest, g.err
}

func (g *GitHubReleases) fetch(ctx context.Context) (Release, error) {
	// The address is latestReleaseURL. Only tests change it.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.url, nil) //nolint:gosec // G704: a fixed address.
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "tributary")
	resp, err := g.client.Do(req) //nolint:gosec // G704: a fixed address.
	if err != nil {
		return Release{}, fmt.Errorf("ask github for the latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("ask github for the latest release: status %d", resp.StatusCode)
	}
	var body struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return Release{}, fmt.Errorf("read the latest release: %w", err)
	}
	version := strings.TrimPrefix(body.TagName, "v")
	// The page shows the address as a link, so it has to be GitHub's own.
	if _, ok := parseVersion(version); !ok || !strings.HasPrefix(body.HTMLURL, "https://github.com/") {
		return Release{}, errors.New("the latest release from github isn't one this server can read")
	}
	return Release{Version: version, URL: body.HTMLURL}, nil
}

// newer says whether latest is a later release than current. A version that isn't
// plain numbers, such as dev, is never older than anything.
func newer(latest, current string) bool {
	l, ok := parseVersion(latest)
	if !ok {
		return false
	}
	c, ok := parseVersion(current)
	if !ok {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var parsed [3]int
	parts := strings.Split(v, ".")
	if len(parts) != len(parsed) {
		return parsed, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return parsed, false
		}
		parsed[i] = n
	}
	return parsed, true
}

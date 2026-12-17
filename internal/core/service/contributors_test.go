package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
	"golang.org/x/time/rate"
)

type historyGateway struct {
	fakeGateway
	mu       sync.Mutex
	reads    []string
	editions map[string]map[string]string
	fail     map[string]error
}

func (g *historyGateway) Fetch(ctx context.Context, world, path string) (domain.RawDocument, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads = append(g.reads, port.ReaderKey(ctx)+" "+world+path)
	return domain.RawDocument{Metadata: g.editions[path], Body: "user: no-body-credit"}, g.fail[path]
}

func TestRetainedEditions(t *testing.T) {
	const history = `# Version History
- [v8](%2Fa%20b.md/v8) - 2026-11-06T01:41:25Z
- [v2](/a%20b.md/v2) - 2026-11-01T01:41:25Z
- [v5](%2Fa%20b.md/v5) - 2026-11-06T01:41:25Z
- [v5](%2Fa%20b.md/v5)
- [v3](mark://another/a%20b.md/v3)
- [v4](/elsewhere.md/v4)
- [v4](/a%20b.md/v9)
- [v0](%2Fa%20b.md/v0)
- [v6](%2Fa%20b.md/v6
- [v7](%xx)
- [v999999999999999999999999999999](/a%20b.md/v1)`
	want := []domain.EditionCredit{
		{Version: 8, Modified: time.Date(2026, 11, 6, 1, 41, 25, 0, time.UTC), Unavailable: true},
		{Version: 5, Modified: time.Date(2026, 11, 6, 1, 41, 25, 0, time.UTC), Unavailable: true},
		{Version: 2, Modified: time.Date(2026, 11, 1, 1, 41, 25, 0, time.UTC), Unavailable: true},
	}
	if got := retainedEditions(history, "/a b.md", 5); !slices.Equal(got, want[1:]) {
		t.Errorf("retained through v5 = %v", got)
	}
	if got := retainedEditions(history, "/a b.md", 0); !slices.Equal(got, want) {
		t.Errorf("retained at head = %v", got)
	}
}

func TestContributorsUsesEditionCredits(t *testing.T) {
	world := &historyGateway{
		raw: domain.RawDocument{Body: `- [v9](/x.md/v9)
- [v8](/x.md/v8)
- [v7](/x.md/v7) - 2026-11-06T01:41:25Z
- [v6](/x.md/v6)
- [v5](/x.md/v5)
- [v4](/x.md/v4)
- [v3](/x.md/v3)
- [v2](/x.md/v2) - 2026-08-01T19:36:15Z`},
		editions: map[string]map[string]string{
			"/x.md/v9": {"version": "9", "user": "later"},
			"/x.md/v8": {"version": "8", "modified": "2026-12-11T17:20:30-05:00", "user": "ada+library@example.org", "agent": "Typesetter"},
			"/x.md/v7": {"version": "7", "agent": "Ada"},
			"/x.md/v6": {"version": "6", "user": "Sam"},
			"/x.md/v5": {"version": "5", "user": " ada+library@example.org ", "agent": "Notebook"},
			"/x.md/v4": {"version": "4", "user": " ", "author": "claim"},
		},
		fail: map[string]error{"/x.md/v2": domain.ErrNotFound, "/x.md/v3": domain.ErrNotFound},
	}
	svc := NewReadingService(world, nil, nil)
	ref := domain.Ref{World: "team", Path: "/x.md"}
	var progress []int
	got, err := svc.Contributors(t.Context(), ref, 8, func(done, total int) {
		if total != 7 {
			t.Errorf("reported %d available editions, want 7", total)
		}
		progress = append(progress, done)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Contributions{Through: 8, Checked: 5, Uncredited: 1,
		Editions: []domain.EditionCredit{
			{Version: 8, Modified: time.Date(2026, 12, 11, 22, 20, 30, 0, time.UTC), User: "ada+library@example.org", Agent: "Typesetter"},
			{Version: 7, Modified: time.Date(2026, 11, 6, 1, 41, 25, 0, time.UTC), Agent: "Ada"},
			{Version: 6, User: "Sam"},
			{Version: 5, User: "ada+library@example.org", Agent: "Notebook"},
			{Version: 4},
			{Version: 3, Unavailable: true},
			{Version: 2, Modified: time.Date(2026, 8, 1, 19, 36, 15, 0, time.UTC), Unavailable: true},
		},
	}
	if !reflect.DeepEqual(got, want) || len(world.reads) != 7 || len(progress) < 2 {
		t.Errorf("got %+v, reads %v, progress %v, want %+v", got, world.reads, progress, want)
	}
}

func TestContributorFetchFailures(t *testing.T) {
	ref := domain.Ref{World: "team", Path: "/x.md"}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"transport", errors.New("broker offline")},
		{"upstream timeout", context.DeadlineExceeded},
		{"wrong edition", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := &historyGateway{
				raw:      domain.RawDocument{Body: "- [v2](/x.md/v2)"},
				editions: map[string]map[string]string{"/x.md/v2": {"version": "9", "user": "wrong edition"}},
				fail:     map[string]error{"/x.md/v2": tc.err},
			}
			got, err := NewReadingService(world, nil, nil).Contributors(t.Context(), ref, 0, nil)
			if len(got.Editions) != 0 || err == nil || !strings.Contains(err.Error(), "fetch contributor edition team/x.md/v2") ||
				(tc.err != nil && !errors.Is(err, tc.err)) {
				t.Fatalf("unexpected credits %+v, error %v", got, err)
			}
		})
	}
}

func TestContributorBudgetIsSharedAndKeepsPartialResults(t *testing.T) {
	world := &historyGateway{
		raw: domain.RawDocument{Body: "- [v5](/x.md/v5)\n- [v4](/x.md/v4)\n- [v3](/x.md/v3)\n- [v2](/x.md/v2)\n- [v1](/x.md/v1)"},
		editions: map[string]map[string]string{
			"/x.md/v5": {"version": "5"}, "/x.md/v4": {"version": "4"}, "/x.md/v3": {"version": "3"}, "/x.md/v2": {"version": "2"},
		},
	}
	svc := NewReadingService(world, nil, nil)
	// One history and one complete batch fit. No more tokens before the deadline.
	svc.creditBudget = rate.NewLimiter(rate.Every(time.Hour), 1+creditBatch)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	ref := domain.Ref{World: "team", Path: "/x.md"}
	got, err := svc.Contributors(port.WithReader(ctx, "one"), ref, 0, nil)
	if err != nil || got.Checked != 4 || len(got.Editions) != 5 || !got.Editions[4].Unavailable {
		t.Fatalf("partial history = %+v, err %v", got, err)
	}
	if _, err := svc.Contributors(port.WithReader(ctx, "two"), ref, 0, nil); !errors.Is(err, errCreditBudget) || len(world.reads) != 4 {
		t.Fatalf("history budget not shared, reads %v, err %v", world.reads, err)
	}
	if _, err := svc.Raw(ctx, ref.World, ref.Path); err != nil {
		t.Errorf("history exhausted the foreground read budget: %v", err)
	}
}

func TestContributorsRechecksAccessAndIsolatesReaders(t *testing.T) {
	world := &historyGateway{
		raw:      domain.RawDocument{Body: "- [v2](/x.md/v2)"},
		editions: map[string]map[string]string{"/x.md/v2": {"version": "2", "user": "Ada"}},
	}
	svc := NewReadingService(world, nil, nil)
	ref := domain.Ref{World: "team", Path: "/x.md"}
	for _, reader := range []string{"one", "one", "two"} {
		credits, err := svc.Contributors(port.WithReader(t.Context(), reader), ref, 0, nil)
		if err != nil || len(credits.Editions) != 1 || credits.Through != 2 {
			t.Fatalf("%s saw %+v, err %v", reader, credits, err)
		}
	}
	if !slices.Equal(world.reads, []string{"one team/x.md/v2", "two team/x.md/v2"}) {
		t.Errorf("pinned reads = %v", world.reads)
	}
	world.err = domain.ErrUnauthorized
	credits, err := svc.Contributors(port.WithReader(t.Context(), "one"), ref, 0, nil)
	if !errors.Is(err, domain.ErrUnauthorized) || len(credits.Editions) != 0 {
		t.Errorf("access changed, got %+v, err %v", credits, err)
	}
}

func TestContributorsStopsOnCancellationOrDeniedEdition(t *testing.T) {
	world := &historyGateway{
		raw:      domain.RawDocument{Body: "- [v2](/note.md/v2)\n- [v1](/note.md/v1)"},
		editions: map[string]map[string]string{"/note.md/v1": {"version": "1", "user": "Ada"}},
		fail:     map[string]error{"/note.md/v2": domain.ErrUnauthorized},
	}
	svc := NewReadingService(world, nil, nil)
	ref := domain.Ref{World: "team", Path: "/note.md"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := svc.Contributors(ctx, ref, 0, nil); !errors.Is(err, context.Canceled) || len(world.reads) != 0 {
		t.Fatalf("canceled history issued %v, err %v", world.reads, err)
	}
	credits, err := svc.Contributors(t.Context(), ref, 0, nil)
	if !errors.Is(err, domain.ErrUnauthorized) || len(credits.Editions) != 0 {
		t.Fatalf("denied edition returned credits %+v, err %v", credits, err)
	}
}

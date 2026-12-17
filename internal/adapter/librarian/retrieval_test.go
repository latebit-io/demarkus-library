package librarian

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/adapter/outbound/markdown"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/nib/ai/llmtest"
)

func TestRetrievalPathFollowsResultsAcrossRounds(t *testing.T) {
	t.Parallel()
	ports := newFakePorts()
	ports.raw.Body += "\n\n## Steps\n\nCheck the release."
	ports.catalog.Hits = []domain.CatalogHit{{World: "root", Path: "/ops/deploy.md"}}
	provider := llmtest.NewScripted(
		llmtest.ToolCalls(
			llmtest.Call("a", "find", `{"query":"deploy"}`),
			llmtest.Call("b", "lookup", `{"query":"deploy"}`),
		),
		llmtest.ToolCalls(
			llmtest.Call("c", "links", `{"path":"/ops/deploy.md"}`),
			llmtest.Call("d", "open", `{"path":"/ops/rollback.md"}`),
		),
		llmtest.ToolCalls(
			llmtest.Call("e", "open", `{"path":"/ops/deploy.md#missing"}`),
			llmtest.Call("f", "open", `{"world":"other","path":"/ops/deploy.md"}`),
		),
		llmtest.ToolCalls(llmtest.Call("g", "open", `{"path":"/ops/deploy.md"}`)),
		llmtest.ToolCalls(llmtest.Call("section", "open", `{"path":"/ops/deploy.md#steps"}`)),
		llmtest.Text("Done."),
		llmtest.ToolCalls(llmtest.Call("h", "open", `{"path":"/ops/deploy.md"}`)),
		llmtest.Text("Again."),
	)
	l := newTestLibrarian(t, provider, ports)
	ask := domain.LibrarianAsk{Conversation: "room", ID: "first", Question: "How do we deploy?"}
	stream, err := l.Ask(context.Background(), ask)
	if err != nil {
		t.Fatal(err)
	}
	var live []domain.LibrarianStep
	for _, ev := range collect(t, stream) {
		switch ev.Kind {
		case domain.LibrarianTrace:
			live = append(live, ev.TraceStep())
		case domain.LibrarianSourceOpened:
			if ev.ReadStep < 1 || ev.ReadStep > len(live) || live[ev.ReadStep-1].Ref != ev.Ref {
				t.Fatalf("unmatched read: %+v", ev)
			}
			live[ev.ReadStep-1].Visit.Read = true
		}
	}
	want := []domain.LibrarianVisit{
		{Tool: "find", Subject: "deploy", Round: 1},
		{Tool: "lookup", Subject: "deploy", Round: 1},
		{Tool: "links", Round: 2, From: 2},   // both searches matched, last in call order wins
		{Tool: "open", Round: 2, Read: true}, // links returned this address in the same round
		{Tool: "open", Subject: "#missing", Round: 3, From: 3},
		{Tool: "open", Round: 3, Read: true}, // another world's document
		{FailedStep: 5},
		{Tool: "open", Round: 4, From: 3, Read: true}, // the failed attempt supplies no results
		{Tool: "open", Round: 5, From: 8, Subject: "#steps", Read: true},
	}
	got := make([]domain.LibrarianVisit, 0, len(live))
	for _, step := range live {
		got = append(got, step.Visit)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("path = %+v, want %+v", got, want)
	}
	if history := l.History(ask.Conversation); len(history) != 1 || !slices.Equal(live, history[0].Steps) || len(history[0].Sources) != 3 {
		t.Fatalf("history disagrees with the stream: %+v", history)
	}
	replay, ok := l.Attach(context.Background(), ask.Conversation, ask.ID)
	if !ok {
		t.Fatal("no replay")
	}
	var again []domain.LibrarianVisit
	for _, ev := range collect(t, replay) {
		if ev.Kind == domain.LibrarianTrace {
			again = append(again, ev.TraceStep().Visit)
		}
	}
	if !slices.Equal(again, want) {
		t.Errorf("replayed path = %+v", again)
	}
	ask.ID = "second"
	stream, err = l.Ask(context.Background(), ask)
	if err != nil {
		t.Fatal(err)
	}
	if next := collect(t, stream)[0].TraceStep().Visit; next.From != 0 || next.Round != 1 {
		t.Errorf("second answer inherited path: %+v", next)
	}
}

// Follow both a leading title link and an ordinary link from a snapshot.
// The history lists two actual editions, with a gap and a foreign row.
func TestRetrievalPathThroughEdition(t *testing.T) {
	t.Parallel()
	ports := newFakePorts()
	ports.versions.Body = `# Version History: /ops/guide.md

- [v4](%2Fops%2Fguide.md/v4) - 2026-09-03T00:00:00Z
- [v3](/different.md/v3)
- [v2](/ops/guide.md/v2) - 2026-09-01T00:00:00Z`
	ports.raw.Body = "# See [more](other.md)\n\n[Next](next.md)\n"
	provider := llmtest.NewScripted(
		llmtest.ToolCalls(llmtest.Call("a", "versions", `{"path":"/ops/guide.md"}`)),
		llmtest.ToolCalls(llmtest.Call("b", "open", `{"path":"/ops/guide.md/v2"}`)),
		llmtest.ToolCalls(
			llmtest.Call("c", "open", `{"path":"/ops/other.md"}`),
			llmtest.Call("d", "open", `{"path":"/ops/next.md"}`),
			llmtest.Call("e", "open", `{"path":"/ops/guide.md/v4"}`),
			llmtest.Call("f", "open", `{"path":"/ops/guide.md/v3"}`),
			llmtest.Call("g", "open", `{"path":"/ops/guide.md/next.md"}`),
		),
		llmtest.Text("Done."),
	)
	lib, err := New(Config{
		Provider: provider, Reader: ports, Catalog: ports, Graph: ports, Map: ports,
		DefaultWorld: "root", RenderFragment: markdown.NewRenderer().RenderFragment,
	})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := lib.Ask(t.Context(), domain.LibrarianAsk{Conversation: "room", ID: "history", Question: "What changed?"})
	if err != nil {
		t.Fatal(err)
	}
	var origins []int
	for _, event := range collect(t, stream) {
		if event.Kind == domain.LibrarianTrace {
			origins = append(origins, event.TraceStep().Visit.From)
		}
	}
	if want := []int{0, 1, 2, 2, 1, 0, 0}; !slices.Equal(origins, want) {
		t.Errorf("origins = %v, want %v", origins, want)
	}
	if calls := ports.rawCalls(); len(calls) != 6 || calls[0] != "root:/ops/guide.md/v2" {
		t.Errorf("unexpected reads: %v", calls)
	}
}

func TestRetrievalPathUsesOnlyVisibleLinks(t *testing.T) {
	t.Parallel()
	ports := newFakePorts()
	ports.raw.Body = "# Guide\n\n## First\n\n[Next](next.md)\n\n## Second\n\n[Other](other.md)\n"
	tool := openTool{reader: ports, defaultWorld: "root", renderFragment: func(body string) (string, error) {
		if !strings.Contains(body, "[Next]") || strings.Contains(body, "[Other]") {
			t.Errorf("rendered more than the opened section: %s", body)
		}
		return `<a href="next.md">Next</a><a href="https://other.org/">external</a>`, nil
	}}
	r := newRun("", "", time.Now(), time.Minute)
	ctx := withRun(context.Background(), r)
	if res := tool.Execute(ctx, call("open", `{"path":"/ops/guide.md#gone"}`)); !res.IsError || len(r.exchange("", false).Sources) != 0 || len(r.takeResults("t1")) != 0 {
		t.Fatal("missing section counted as a read")
	}
	if res := tool.Execute(ctx, call("open", `{"path":"/ops/guide.md#first"}`)); res.IsError {
		t.Fatal(res.Content)
	}
	want := []domain.Ref{{World: "root", Path: "/ops/guide.md"}, {World: "root", Path: "/ops/next.md"}}
	if got := r.takeResults("t1"); !slices.Equal(got, want) {
		t.Errorf("results = %+v, want %+v", got, want)
	}
	if got := len(ports.rawCalls()); got != 2 {
		t.Errorf("graph caused additional reads: %d", got)
	}
}

// A withheld catalog row must never explain an address guessed later.
func TestRetrievalPathHonorsToolLimits(t *testing.T) {
	t.Parallel()
	ports := newFakePorts()
	ports.floor.Worlds = append(ports.floor.Worlds, domain.FloorWorld{
		Portal: true, World: domain.WorldInfo{Name: "portal"}, Docs: []domain.FloorDoc{{Path: "/hidden.md"}},
	})
	ports.entries = slices.Repeat([]domain.IndexEntry{{World: "root", Path: "/hit.md"}}, maxFindRows)
	ports.entries = append(ports.entries, domain.IndexEntry{World: "root", Path: "/hit-hidden.md"})
	docs := slices.Repeat([]domain.FloorDoc{{Path: "/hit.md"}}, mapClusterDocs)
	ports.worldMap.Clusters = []domain.WorldCluster{{Docs: append(docs, domain.FloorDoc{Path: "/hidden.md"})}}
	ports.worldMap.Edges = []domain.Edge{{From: domain.Ref{Path: "/hit.md"}, To: domain.Ref{Path: "/linked.md"}}}
	r := newRun("", "", time.Now(), time.Minute)
	ctx := withRun(context.Background(), r)
	for _, tt := range []struct {
		tool  toolWithStep
		args  string
		count int
		last  string
	}{
		{&worldsTool{maps: ports}, "{}", 1, "/index.md"},
		{&findTool{reader: ports}, `{"query":"hit"}`, maxFindRows, "/hit.md"},
		{&mapTool{maps: ports, defaultWorld: "root"}, "{}", mapClusterDocs + 2, "/linked.md"},
	} {
		name := tt.tool.Definition().Function.Name
		res := tt.tool.Execute(ctx, call(name, tt.args))
		got := r.takeResults("t1")
		if res.IsError || len(got) != tt.count || got[len(got)-1] != (domain.Ref{World: "root", Path: tt.last}) {
			t.Errorf("%s returned %+v for %s", name, got, res.Content)
		}
		for _, ref := range got {
			if strings.Contains(ref.Path, "hidden") {
				t.Errorf("%s recorded hidden row %v", name, ref)
			}
		}
	}
}

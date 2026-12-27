package librarian

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	nibagent "github.com/latebit-io/nib/agent"
	"github.com/latebit-io/nib/ai/llm"
	"github.com/latebit-io/nib/ai/llmtest"
)

func call(name, args string) llm.ToolCall {
	return llmtest.Call("t1", name, args)
}

func TestFindTool_FiltersAndScopes(t *testing.T) {
	t.Parallel()

	tool := &findTool{reader: newFakePorts()}
	res := tool.Execute(context.Background(), call("find", `{"query":"deploy"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !strings.Contains(res.Content, "mark://root/ops/deploy.md — Deploy runbook [published]") {
		t.Errorf("missing match line:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "palette") {
		t.Errorf("non-matching entry leaked:\n%s", res.Content)
	}

	res = tool.Execute(context.Background(), call("find", `{"query":"zzz-nothing"}`))
	if res.IsError || !strings.Contains(res.Content, "No titles or paths match") {
		t.Errorf("empty result not reported honestly: %+v", res)
	}
}

func TestFindTool_RequiresQuery(t *testing.T) {
	t.Parallel()

	tool := &findTool{reader: newFakePorts()}
	if res := tool.Execute(context.Background(), call("find", `{}`)); !res.IsError {
		t.Errorf("missing query accepted: %+v", res)
	}
}

func TestFindTool_DisclosesPartialLookup(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.entriesErr = &domain.PartialLookupError{Failed: 1, Worlds: 3}
	res := (&findTool{reader: ports}).Execute(context.Background(), call("find", `{"query":"deploy"}`))
	if res.IsError || !strings.Contains(res.Content, "Deploy runbook") ||
		!strings.Contains(res.Content, "lookup incomplete: 1 of 3 worlds failed") {
		t.Errorf("partial result not retained and disclosed: %+v", res)
	}

	ports.entries = nil
	res = (&findTool{reader: ports}).Execute(context.Background(), call("find", `{"query":"deploy"}`))
	if res.IsError || strings.Contains(res.Content, "No titles or paths match") ||
		!strings.Contains(res.Content, "No matches in available worlds") {
		t.Errorf("partial-empty result reported authoritatively: %+v", res)
	}
}

func TestOpenTool_DefaultWorldMetadataAndTruncation(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = strings.Repeat("x", maxOpenBytes+500)
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md","force":true}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !strings.HasPrefix(res.Content, "mark://root/ops/deploy.md\n") {
		t.Errorf("missing address header:\n%.120s", res.Content)
	}
	if !strings.Contains(res.Content, "title: Deploy runbook") {
		t.Errorf("missing metadata line:\n%.200s", res.Content)
	}
	if !strings.Contains(res.Content, "[truncated — 500 more bytes]") {
		t.Errorf("oversized body not truncated with a note")
	}
	if got := ports.rawCalls(); len(got) != 1 || got[0] != "root:/ops/deploy.md" {
		t.Errorf("Raw calls = %v; want default world applied", got)
	}
}

func TestOpenTool_TruncationIsRuneSafe(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	// Fill so a multi-byte rune straddles the cut boundary.
	ports.raw.Body = strings.Repeat("x", maxOpenBytes-1) + "→ tail"
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md","force":true}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !utf8.ValidString(res.Content) {
		t.Error("truncated body is not valid UTF-8")
	}
	if strings.Contains(res.Content, "�") {
		t.Error("truncation produced a replacement character")
	}
}

func TestTools_MalformedArgsErrorNotPanic(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	for _, tc := range []struct {
		name string
		res  nibagent.ToolResult
	}{
		{"find", (&findTool{reader: ports}).Execute(context.Background(), call("find", `{"query": 42}`))},
		{"open", (&openTool{reader: ports, defaultWorld: "root"}).Execute(context.Background(), call("open", `not-json`))},
		{"links", (&linksTool{graph: ports, reader: ports, defaultWorld: "root"}).Execute(context.Background(), call("links", `[1,2]`))},
		{"lookup", (&lookupTool{catalog: ports}).Execute(context.Background(), call("lookup", `{"full_text":"yes"}`))},
		{"versions", (&versionsTool{catalog: ports, defaultWorld: "root"}).Execute(context.Background(), call("versions", `"x"`))},
		{"recent", (&recentTool{catalog: ports, now: time.Now}).Execute(context.Background(), call("recent", `{"days":"seven"}`))},
		{"map", (&mapTool{maps: ports, defaultWorld: "root"}).Execute(context.Background(), call("map", `{"world":7}`))},
	} {
		if !tc.res.IsError {
			t.Errorf("%s: malformed args accepted: %+v", tc.name, tc.res)
		}
	}
}

func TestLinksTool_EmptyIsHonest(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.hood.Out = nil
	tool := &linksTool{graph: ports, reader: ports, defaultWorld: "root"}
	res := tool.Execute(context.Background(), call("links", `{"path":"/lonely.md"}`))
	if res.IsError || !strings.Contains(res.Content, "No links found and no backlinks observed yet") {
		t.Errorf("cold state not honest: %+v", res)
	}
}

func TestLinksTool_UnobservedDocumentReadsItsOwnLinks(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.hood.Out = nil
	ports.rendered = domain.Document{Path: "/ops/deploy.md", HTML: `<p>See <a href="rollback.md">rollback</a>, ` +
		`<a href="mark://soul/adr/0001.md#why">the ADR</a>, <a href="rollback.md">again</a>, ` +
		`<a href="https://example.com">elsewhere</a>, <a href="/ops/">the stacks</a> and <a href="#steps">steps</a>.</p>`}
	res := (&linksTool{graph: ports, reader: ports, defaultWorld: "root"}).Execute(context.Background(), call("links", `{"path":"/ops/deploy.md"}`))
	want := "links to (read from the document):\n  mark://root/ops/rollback.md\n  mark://soul/adr/0001.md\n"
	if res.IsError || !strings.Contains(res.Content, want) {
		t.Errorf("fallback links = %q; want %q", res.Content, want)
	}
}

func TestLookupTool_RendersHitsAndDisclosesFallback(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.catalog = domain.CatalogResult{Hits: []domain.CatalogHit{{
		World: "soul", Path: "/debugging.md", Anchor: "poison-lock",
		Title: "Debugging", Tags: []string{"ops"}, Status: "published", Snippet: "raise the sysctl first",
	}}}
	res := (&lookupTool{catalog: ports}).Execute(context.Background(), call("lookup", `{"query":"sysctl","tag":"#ops","full_text":true}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{
		"Section-text search is not available here",
		"mark://soul/debugging.md#poison-lock — Debugging [published] (tags: ops)\n",
		`"raise the sysctl first"`,
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("missing %q:\n%s", want, res.Content)
		}
	}
	if got := ports.queries[0]; got.Query != "sysctl" || got.Tag != "ops" || got.Match != domain.MatchBody {
		t.Errorf("query = %+v; want sysctl, tag ops, body match", got)
	}

	ports.catalog = domain.CatalogResult{}
	res = (&lookupTool{catalog: ports}).Execute(context.Background(), call("lookup", `{"query":"nothing"}`))
	if res.IsError || !strings.Contains(res.Content, "No catalog entries match") {
		t.Errorf("empty result not reported honestly: %+v", res)
	}
	if res := (&lookupTool{catalog: ports}).Execute(context.Background(), call("lookup", `{}`)); !res.IsError {
		t.Errorf("lookup without query or tag accepted: %+v", res)
	}
}

func TestVersionsTool_ListsEditions(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.versions = domain.RawDocument{Body: "# Version History: /ops/deploy.md\n\n- [v2](/ops/deploy.md/v2) - 2026-09-01T00:00:00Z\n"}
	res := (&versionsTool{catalog: ports, defaultWorld: "root"}).Execute(context.Background(), call("versions", `{"path":"/ops/deploy.md"}`))
	if res.IsError || !strings.Contains(res.Content, "- [v2](/ops/deploy.md/v2)") ||
		!strings.Contains(res.Content, "open /ops/deploy.md/v<N>") {
		t.Errorf("versions = %+v", res)
	}
}

func TestRecentTool_WindowsTheCatalog(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.catalog = domain.CatalogResult{Hits: []domain.CatalogHit{{
		World: "soul", Path: "/journal/2026-10-22.md", Title: "Journal", Status: "published",
	}}}
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	tool := &recentTool{catalog: ports, now: func() time.Time { return now }}
	res := tool.Execute(context.Background(), call("recent", `{"days":3,"tag":"#journal","world":"soul"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{"Modified since 2026-10-19", "mark://soul/journal/2026-10-22.md — Journal [published]"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("missing %q:\n%s", want, res.Content)
		}
	}
	q := ports.queries[len(ports.queries)-1]
	if q.Since != now.Add(-3*24*time.Hour) || q.Tag != "journal" || q.World != "soul" || q.Query != "" {
		t.Errorf("query = %+v", q)
	}

	// A window past the cap clamps; an empty window says so plainly.
	ports.catalog = domain.CatalogResult{}
	res = tool.Execute(context.Background(), call("recent", `{"days":9999}`))
	if res.IsError || !strings.Contains(res.Content, "Nothing changed in the last 365 days") {
		t.Errorf("empty window = %+v", res)
	}
	if q := ports.queries[len(ports.queries)-1]; q.Since != now.Add(-365*24*time.Hour) {
		t.Errorf("uncapped window: since = %v", q.Since)
	}
}

func TestMapTool_RendersClustersAndLinks(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	docs := make([]domain.FloorDoc, 0, mapClusterDocs+2)
	for i := range mapClusterDocs + 2 {
		docs = append(docs, domain.FloorDoc{Path: fmt.Sprintf("/adr/%04d.md", i), Title: fmt.Sprintf("ADR %d", i)})
	}
	ports.worldMap = domain.WorldMap{
		World: domain.WorldInfo{Name: "soul"},
		Clusters: []domain.WorldCluster{
			{Dir: "", ListPath: "/", Docs: []domain.FloorDoc{{Path: "/index.md", Title: "Hub", Status: "published"}}},
			{Dir: "adr", ListPath: "/adr/", Docs: docs},
		},
		Edges: []domain.Edge{{From: domain.Ref{World: "soul", Path: "/index.md"}, To: domain.Ref{World: "soul", Path: "/adr/0000.md"}}},
	}
	tool := &mapTool{maps: ports, defaultWorld: "root"}
	res := tool.Execute(context.Background(), call("map", `{"world":"soul"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{
		"world soul — 9 documents in 2 clusters",
		"(root) (1):\n  /index.md — Hub [published]",
		"adr/ (8):",
		"  /adr/0005.md — ADR 5\n  +2 more under /adr/",
		"links among the mapped documents:\n  /index.md -> /adr/0000.md",
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("missing %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "/adr/0006.md") {
		t.Errorf("cluster not capped at %d docs:\n%s", mapClusterDocs, res.Content)
	}

	ports.worldMap = domain.WorldMap{Unreadable: true}
	if res := tool.Execute(context.Background(), call("map", `{}`)); !res.IsError || !strings.Contains(res.Content, "world root is unreadable") {
		t.Errorf("unreadable map = %+v", res)
	}
}

func TestMapTool_HeaderCountsTheCatalog(t *testing.T) {
	t.Parallel()

	clusters := []domain.WorldCluster{{Dir: "", ListPath: "/", Docs: []domain.FloorDoc{{Path: "/a.md"}, {Path: "/b.md"}}}}
	for _, tt := range []struct {
		name string
		size domain.CatalogSize
		want string
	}{
		{name: "whole catalog read", want: "world soul — 2 documents in 1 clusters\n"},
		{name: "server reports the total", size: domain.CatalogSize{Truncated: true, Total: 900}, want: "world soul — 900 documents; the top 2 in 1 clusters\n"},
		{name: "cut without a total", size: domain.CatalogSize{Truncated: true}, want: "world soul — 2+ documents; the top 2 in 1 clusters\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ports := newFakePorts()
			ports.worldMap = domain.WorldMap{World: domain.WorldInfo{Name: "soul"}, Clusters: clusters, CatalogSize: tt.size}
			res := (&mapTool{maps: ports, defaultWorld: "soul"}).Execute(context.Background(), call("map", `{}`))
			if res.IsError || !strings.HasPrefix(res.Content, tt.want) {
				t.Errorf("header = %q, want prefix %q", res.Content, tt.want)
			}
		})
	}
}

func TestOpenTool_RecordsSourceForTheRun(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body += "\n\n## Steps\n\nCheck the release."
	r := newRun("", "q", time.Now(), 0)
	ctx := withRun(context.Background(), r)
	tool := &openTool{reader: ports, defaultWorld: "root"}
	for _, args := range []string{`{"path":"/ops/deploy.md"}`, `{"path":"/ops/deploy.md#steps"}`} {
		if res := tool.Execute(ctx, call("open", args)); res.IsError {
			t.Fatalf("open %s: %s", args, res.Content)
		}
	}

	got := r.exchange("", false).Sources
	want := []domain.LibrarianSource{{World: "root", Path: "/ops/deploy.md", Title: "Deploy runbook", Version: "4"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sources = %+v; want one entry however often opened: %+v", got, want)
	}
}

func TestDocRef_ResolvesHowAModelWritesPaths(t *testing.T) {
	t.Parallel()

	ref := func(world, path string) domain.Ref { return domain.Ref{World: world, Path: path} }
	tests := []struct {
		name, args string
		want       domain.Ref
		anchor     string
		wantOK     bool
	}{
		{name: "absolute path", args: `{"path":"/plans/x.md"}`, want: ref("root", "/plans/x.md"), wantOK: true},
		{name: "named world", args: `{"path":"/plans/x.md","world":"latebit"}`, want: ref("latebit", "/plans/x.md"), wantOK: true},
		{name: "no leading slash", args: `{"path":"plans/x.md","world":"latebit"}`, want: ref("latebit", "/plans/x.md"), wantOK: true},
		{name: "bare file name", args: `{"path":" index.md "}`, want: ref("root", "/index.md"), wantOK: true},
		{name: "full address", args: `{"path":"mark://latebit/plans/x.md"}`, want: ref("latebit", "/plans/x.md"), wantOK: true},
		{name: "full address beats the world", args: `{"path":"mark://latebit/plans/x.md","world":"root"}`, want: ref("latebit", "/plans/x.md"), wantOK: true},
		{name: "section of an edition", args: `{"path":"mark://latebit/plans/x.md/v3#next-steps"}`, want: ref("latebit", "/plans/x.md/v3"), anchor: "next-steps", wantOK: true},
		{name: "address without a path", args: `{"path":"mark://latebit"}`, want: ref("latebit", "/"), wantOK: true},
		{name: "path copied from a document link", args: `{"path":"/my%20notes/a%23b.md#top"}`, want: ref("root", "/my notes/a#b.md"), anchor: "top", wantOK: true},
		{name: "edition link with an escaped slash", args: `{"path":"%2Fops%2Fdeploy.md/v2"}`, want: ref("root", "/ops/deploy.md/v2"), wantOK: true},
		{name: "escaped address", args: `{"path":"mark://latebit/my%20notes/100%25.md"}`, want: ref("latebit", "/my notes/100%.md"), wantOK: true},
		{name: "never escaped stays as written", args: `{"path":"/notes/100%?.md"}`, want: ref("root", "/notes/100%?.md"), wantOK: true},
		{name: "listing stays a listing", args: `{"path":"plans/"}`, want: ref("root", "/plans/"), wantOK: true},
		{name: "web address", args: `{"path":"https://example.com/x.md"}`},
		{name: "section alone", args: `{"path":"#next-steps"}`},
		{name: "blank", args: `{"path":" "}`},
		{name: "malformed", args: `{"path":`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, anchor, ok := docRef(tt.args, "root")
			if got != tt.want || anchor != tt.anchor || ok != tt.wantOK {
				t.Errorf("docRef(%s) = %+v, %q, %v; want %+v, %q, %v", tt.args, got, anchor, ok, tt.want, tt.anchor, tt.wantOK)
			}
		})
	}
}

func TestTools_PrintPathsTheyTakeBack(t *testing.T) {
	t.Parallel()

	const name = "/my notes/a#b?100%.md"
	doc := domain.Ref{World: "root", Path: name}
	ports := newFakePorts()
	ports.floor.Worlds[0].Docs = []domain.FloorDoc{{Path: name, Title: "T"}}
	ports.entries = []domain.IndexEntry{{Title: "T", Path: name, World: "root"}}
	ports.catalog.Hits = []domain.CatalogHit{{World: "root", Path: name, Title: "T"}}
	ports.hood = domain.Neighborhood{Out: []domain.Ref{doc}, In: []domain.Ref{doc}}
	ports.raw.Body = "# T\n\n" + strings.Repeat("x", outlineThreshold)
	ports.worldMap = domain.WorldMap{
		Clusters: []domain.WorldCluster{{Docs: []domain.FloorDoc{{Path: name, Title: "T"}}}},
		Edges:    []domain.Edge{{From: doc, To: doc}},
	}
	l := newTestLibrarian(t, llmtest.NewScripted(), ports)
	args := map[string]string{
		"worlds": `{}`, "map": `{}`, "find": `{"query":"T"}`, "lookup": `{"query":"T"}`, "recent": `{}`,
		"open":     `{"path":"` + domain.MarkURL("root", name) + `"}`,
		"links":    `{"path":"` + domain.MarkURL("root", name) + `"}`,
		"versions": `{"path":"` + domain.EscapePath(name) + `"}`,
	}
	for _, tool := range l.tools {
		toolName := tool.Definition().Function.Name
		t.Run(toolName, func(t *testing.T) {
			t.Parallel()
			res := tool.Execute(t.Context(), call(toolName, args[toolName]))
			if res.IsError || !strings.Contains(res.Content, domain.EscapePath(name)) || strings.Contains(res.Content, name) {
				t.Errorf("%s = %+v; want the path escaped wherever it is printed", toolName, res)
			}
		})
	}
}

func TestDescribe_NarratesToolCalls(t *testing.T) {
	t.Parallel()

	l := newTestLibrarian(t, llmtest.NewScripted(), newFakePorts())
	deploy := domain.Ref{World: "root", Path: "/ops/deploy.md"}
	tests := []struct {
		name, tool, args string
		want             domain.LibrarianStep
	}{
		{"worlds", "worlds", "{}", domain.LibrarianStep{Text: "surveyed the worlds"}},
		{"find in a world", "find", `{"query":"deploy","world":"soul"}`, domain.LibrarianStep{Text: `searched names for "deploy" in soul`, Visit: domain.LibrarianVisit{Subject: "deploy"}}},
		{"body lookup", "lookup", `{"query":"sysctl","tag":"ops","full_text":true}`, domain.LibrarianStep{Text: `looked up "sysctl" tagged #ops in section text`, Visit: domain.LibrarianVisit{Subject: "sysctl #ops"}}},
		{"open", "open", `{"path":"/ops/deploy.md"}`, domain.LibrarianStep{Text: "opened", Ref: deploy}},
		{"open a section", "open", `{"path":"/ops/deploy.md#steps"}`, domain.LibrarianStep{Text: "opened §steps of", Ref: deploy, Visit: domain.LibrarianVisit{Subject: "#steps"}}},
		{"links", "links", `{"path":"/ops/deploy.md"}`, domain.LibrarianStep{Text: "traced the links of", Ref: deploy}},
		{"versions", "versions", `{"path":"/ops/deploy.md","world":"root"}`, domain.LibrarianStep{Text: "listed the editions of", Ref: deploy}},
		{"recent default window", "recent", `{}`, domain.LibrarianStep{Text: "checked what changed in the last 7 days"}},
		{"recent in a world", "recent", `{"days":1,"world":"soul"}`, domain.LibrarianStep{Text: "checked what changed in the last day in soul"}},
		{"map default world", "map", `{}`, domain.LibrarianStep{Text: "mapped world root", Visit: domain.LibrarianVisit{Subject: "root"}}},
		{"malformed falls back raw", "open", `{"force":true}`, domain.LibrarianStep{Text: "open force=true"}},
		{"unknown tool falls back raw", "mystery", `{"a":"b"}`, domain.LibrarianStep{Text: `mystery a="b"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := l.describe(tt.tool, tt.args); got != tt.want {
				t.Errorf("describe(%s, %s) = %+v; want %+v", tt.tool, tt.args, got, tt.want)
			}
		})
	}
}

func TestWorldsTool_RendersWorldsAndDocs(t *testing.T) {
	t.Parallel()

	tool := &worldsTool{maps: newFakePorts()}
	res := tool.Execute(context.Background(), call("worlds", ""))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{"world root", "/index.md — root hub [published]"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("missing %q:\n%s", want, res.Content)
		}
	}
}

func TestCompactArgs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{`{"query":"deploy","world":"root"}`, `query="deploy" world="root"`},
		{`{}`, ""},
		{"", ""},
		{`{"n": 3}`, "n=3"},
	} {
		if got := compactArgs(tc.in); got != tc.want {
			t.Errorf("compactArgs(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
	if got := compactArgs("{broken"); got != "{broken" {
		t.Errorf("unparseable args should pass through; got %q", got)
	}
}

const outlineTestDoc = `# Big Doc

Opening paragraph of the big doc.

## Setup

Setup body.

## Usage

Usage body.
`

// bigStructuredDoc pads outlineTestDoc past the outline threshold while
// keeping real headings.
func bigStructuredDoc() string {
	return outlineTestDoc + "\n## Filler\n\n" + strings.Repeat("filler line\n", 900)
}

func TestOpenTool_LargeDocReturnsOutline(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = bigStructuredDoc()
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{
		"mode: outline",
		"size: ",
		"- Setup (#setup,",
		"Opening paragraph of the big doc.",
		"open /ops/deploy.md#<anchor> for a section; force for the full body",
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("outline missing %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "filler line") {
		t.Error("outline should not include section bodies")
	}
}

func TestOpenTool_SectionOpen(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = bigStructuredDoc()
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md#setup"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	for _, want := range []string{"section: #setup", "## Setup", "Setup body."} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("section open missing %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "Usage body.") || strings.Contains(res.Content, "mode: outline") {
		t.Errorf("section open leaked other content:\n%.300s", res.Content)
	}
	if got := ports.rawCalls(); len(got) != 1 || got[0] != "root:/ops/deploy.md" {
		t.Errorf("Raw calls = %v; the #anchor must be stripped before the world read", got)
	}
}

func TestOpenTool_SectionNotFoundListsAnchors(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = outlineTestDoc
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md#nope"}`))
	if !res.IsError {
		t.Fatal("missing section should be a tool error")
	}
	if !strings.Contains(res.Content, "available anchors") || !strings.Contains(res.Content, "setup") {
		t.Errorf("error should list available anchors:\n%s", res.Content)
	}
}

func TestOpenTool_SmallDocKeepsFullBody(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = outlineTestDoc
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Setup body.") || !strings.Contains(res.Content, "Usage body.") {
		t.Errorf("small doc should return the full body:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "mode: outline") {
		t.Error("small doc should not be outlined")
	}
}

func TestOpenTool_ForceReturnsFullBody(t *testing.T) {
	t.Parallel()

	ports := newFakePorts()
	ports.raw.Body = bigStructuredDoc()
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md","force":true}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if strings.Contains(res.Content, "mode: outline") {
		t.Error("force should bypass outline mode")
	}
	if !strings.Contains(res.Content, "filler line") {
		t.Error("force should return the body")
	}
}

func TestOpenTool_HugeOutlineKeepsFooter(t *testing.T) {
	t.Parallel()

	// Enough headings that the rendered outline alone exceeds the 16KB
	// cap: the tree gets truncated, the navigation footer must survive.
	var doc strings.Builder
	doc.WriteString("# Monster\n\nOpening paragraph.\n\n")
	for i := range 1200 {
		fmt.Fprintf(&doc, "## Section heading number %d with some length to it\n\nbody\n\n", i)
	}
	ports := newFakePorts()
	ports.raw.Body = doc.String()
	tool := &openTool{reader: ports, defaultWorld: "root"}

	res := tool.Execute(context.Background(), call("open", `{"path":"/ops/deploy.md"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !strings.Contains(res.Content, "[outline truncated —") {
		t.Error("oversized outline should carry its own truncation note")
	}
	if !strings.HasSuffix(strings.TrimRight(res.Content, "\n"), "open /ops/deploy.md#<anchor> for a section; force for the full body") {
		t.Errorf("navigation footer must survive outline truncation; tail:\n%s", res.Content[len(res.Content)-200:])
	}
	if strings.Contains(res.Content, "\n\n[truncated —") {
		t.Error("generic truncation must not fire on outline mode")
	}
	if !utf8.ValidString(res.Content) {
		t.Error("truncated outline is not valid UTF-8")
	}
}

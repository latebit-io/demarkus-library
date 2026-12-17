package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestContributorLinksUseTheAddressedPane(t *testing.T) {
	svc := &fakeReading{contributions: domain.Contributions{
		Through: 7, Checked: 6, Uncredited: 1,
		Editions: []domain.EditionCredit{
			{Version: 7, Modified: time.Date(2026, 12, 2, 19, 32, 47, 0, time.UTC), User: "sam@example.org", Agent: "Notebook"},
			{Version: 6, User: "Mira <script>"},
			{Version: 5, User: "sam@example.org", Agent: "Notebook"},
			{Version: 4, User: "Mira <script>", Agent: "Typesetter"},
			{Version: 3, Agent: "Notebook"},
			{Version: 2, Unavailable: true},
			{Version: 1},
		},
	}}
	app := paneScrollApp(t, svc)
	for _, tc := range []struct{ current, target string }{
		{"", "/w/team/d/note.md/v4"},
		{"/t/u/~/team/d/note.md/~/team/d/next.md?meta=1", "/t/u/~/team/d/note.md/~/team/d/note.md/v4"},
		{"/t/u/~/team/d/note.md/~/team/d/next.md?reader=1", "/t/u/~/team/d/note.md/~/team/d/note.md/v4?reader=2"},
	} {
		rec := getFrom(app, "/w/team/contributors/note.md?through=7", tc.current)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" ||
			!strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("contributor response %d %v", rec.Code, rec.Header())
		}
		body := strings.NewReplacer("<wbr/>", "", "<wbr>", "").Replace(rec.Body.String())
		if strings.Contains(body, `aria-label="Open edition 2"`) {
			t.Error("unavailable edition links to an unreadable snapshot")
		}
		for _, want := range []string{`hx-target="find .contributor-body"`, "People", "Writing agents",
			"Mira &lt;script&gt;", "2 editions", "With <bdi>Typesetter</bdi>", "By <bdi>sam@example.org</bdi>",
			"No user recorded", "No agent recorded", "Timeline", "Newest first",
			`datetime="2026-12-02T19:32:47Z"`, "19:32 UTC", "No contributor recorded", "Edition unavailable",
			`aria-label="Open edition 4"`, "Try again", "Typesetter", "1 edition", "6 of 7 editions checked", "1 uncredited",
			`href="` + tc.target + `"`, "event: done"} {
			if !strings.Contains(body, want) {
				t.Errorf("from %q missing %q in %s", tc.current, want, body)
			}
		}
	}
}

func TestContributorEditionPaths(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "Notes"}, contributions: domain.Contributions{
		Through: 1, Checked: 1, Editions: []domain.EditionCredit{{Version: 1, User: "A"}},
	}}
	app := paneScrollApp(t, svc)
	for _, tc := range []struct{ existing, escaped, path string }{
		{"", "/a%23b.md", "/a#b.md"},
		{"/u/~/team/d/old%3F%20name.md/~", "/%2523%20caf%C3%A9.md", "/%23 café.md"},
		{"/team/d/%7E/first.md/~/v/~", "/%257E/a%3Fb.md", "/%7E/a?b.md"},
	} {
		current := "/t" + tc.existing + "/team/d" + tc.escaped
		edition := current + "/~/team/d" + tc.escaped + "/v1"
		idx := "0"
		if tc.existing != "" {
			idx = "2"
		}
		rec := getFrom(app, "/w/team/contributors"+tc.escaped, current+"?meta="+idx)
		if n := strings.Count(rec.Body.String(), `href="`+edition+`"`); n != 2 {
			t.Errorf("expected overview and timeline links to %q, found %d", edition, n)
		}
		if r := get(app, edition); r.Code != http.StatusOK || !slices.Contains(svc.calls, "Read "+tc.path+"/v1") {
			t.Errorf("following %q returned %d, reads %v", edition, r.Code, svc.calls)
		}
	}
}

func TestContributorNoteCountsRetainedEditions(t *testing.T) {
	svc := &fakeReading{contributions: domain.Contributions{
		Through: 9, Checked: 1, Editions: []domain.EditionCredit{{Version: 9}, {Version: 8, Unavailable: true}},
	}}
	rec := get(readingApp(t, svc), "/w/team/contributors/note.md?through=9")
	if !strings.Contains(rec.Body.String(), "1 of 2 editions checked") {
		t.Error("the count must exclude editions that are no longer retained")
	}
}

func TestContributorRequestBoundaries(t *testing.T) {
	svc := &fakeReading{err: errors.New("private upstream error")}
	app := readingApp(t, svc)
	for _, path := range []string{"/w/team/contributors/", "/w/team/contributors/note.md/v2",
		"/w/team/contributors/note.md?through=-1", "/w/team/contributors/note.md?through=bad"} {
		if rec := get(app, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d", path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/w/team/contributors/note.md", http.NoBody)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(svc.calls) != 0 {
		t.Fatalf("rejected requests reached %v, HTTP %d", svc.calls, rec.Code)
	}
	body := get(app, "/w/team/contributors/note.md").Body.String()
	if strings.Contains(body, "private upstream error") || !strings.Contains(body, "Try again") || !strings.Contains(body, "event: done") {
		t.Fatalf("expected a retryable, closed response, got %s", body)
	}
}

func TestEditionDetailsScopeCreditsToSnapshot(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "A history", Path: "/note.md/v3", Version: "3", User: "sam@example.org", Agent: "Notebook",
		Status: "accepted", Modified: "2026-10-06T23:10:04Z"}}
	app := paneScrollApp(t, svc)
	body := get(app, "/t/team/d/note.md/v3?reader=0").Body.String()
	for _, want := range []string{`href="/w/team/versions/note.md"`, `hx-sse:connect="/w/team/contributors/note.md?through=3"`,
		`href="/w/team/raw/note.md/v3"`, "6 Oct 2026", "Edited by <bdi>sam<wbr>@example.org</bdi>", "<dt>user</dt><dd>sam@example.org</dd>", "Writing agent <bdi>Notebook"} {
		if !strings.Contains(body, want) {
			t.Errorf("pinned record missing %q", want)
		}
	}
	for _, call := range svc.calls {
		if strings.HasPrefix(call, "Contributors ") {
			t.Fatalf("opening Reader loaded credits: %s", call)
		}
	}
	get(app, "/w/team/versions/note.md/v3")
	if svc.calls[len(svc.calls)-1] != "History /note.md" {
		t.Errorf("history read %v", svc.calls)
	}
}

func TestContributorHistoryUsesDocumentAddress(t *testing.T) {
	for _, tc := range []struct{ path, version, history, credits string }{
		{"/a b.md/v3", "", "/a%20b.md", "/a%20b.md?through=3"},
		{"/a#b.md", "12", "/a%23b.md", "/a%23b.md?through=12"},
		{"/notes/v2", "", "/notes/v2", "/notes/v2"},
	} {
		record := recordFor("team", domain.Document{Path: tc.path, Version: tc.version})
		if record.HistoryURL != "/w/team/versions"+tc.history || record.ContributorsURL != "/w/team/contributors"+tc.credits {
			t.Errorf("%q links to history %q and contributors %q", tc.path, record.HistoryURL, record.ContributorsURL)
		}
	}
}

func TestAnonymousEditionKeepsItsTimeline(t *testing.T) {
	svc := &fakeReading{contributions: domain.Contributions{
		Through: 1, Checked: 1, Uncredited: 1,
		Editions: []domain.EditionCredit{{Version: 1}},
	}}
	body := get(readingApp(t, svc), "/w/team/contributors/guide.md?through=1").Body.String()
	for _, want := range []string{`aria-label="Edit timeline">`, "No contributor recorded", "1 edition checked", "Date unavailable", `href="/w/team/d/guide.md/v1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("uncredited timeline missing %q", want)
		}
	}
	if strings.Contains(body, "credit-sort") || strings.Contains(body, "credit-overview") {
		t.Error("uncredited single edition offered empty views")
	}
}

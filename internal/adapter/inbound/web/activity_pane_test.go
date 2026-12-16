package web

import (
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The activity pane lists the reader's pulse beside any pane, its links
// continuing the trail from it and the dock naming it; only the focused pane
// streams.
func TestActivityPane(t *testing.T) {
	live := &fakeWatcher{pulses: [][]domain.Pulse{{pulseOf(domain.OpPublish, "team-a", "/plans/q4.md", 3)}}}
	beside := trail{Panes: []paneAddr{doc("w.io", "/x.md"), {Kind: paneActivity}}, Focus: 1, Reader: -1, Meta: -1}
	tests := []struct {
		name       string
		path       string
		want       []string
		wantStream string
	}{
		{"focused beside a doc", "/t/w.io/d/x.md/~/v", []string{
			`href="/t/w.io/d/x.md/~/v/~/team-a/d/plans/q4.md"`, `>Q4</a>`,
			`href="/t/w.io/d/x.md/~/v/~/team-a/d/plans/q4.md/v3"`,
			`<a class="dock-link" href="/t/w.io/d/x.md/~/v"><span class="dock-title">Recent activity</span>`,
		}, livePulseURL(beside, 1)},
		{"left of the focus", "/t/v/~/w.io/d/x.md", []string{
			`href="/t/v/~/team-a/d/plans/q4.md"`, `>Q4</a>`,
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := get(roomApp(t, pulseRoom(live)), tt.path).Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("canvas lacks %q", want)
				}
			}
			if got := pulseStreamURL(body); got != tt.wantStream {
				t.Errorf("stream = %q, want %q", got, tt.wantStream)
			}
		})
	}
}

// pulseStreamURL is the pulse's stream in body, "" when none connects.
func pulseStreamURL(body string) string {
	for _, m := range sseConnect.FindAllStringSubmatch(body, -1) {
		if strings.HasPrefix(m[1], LivePulsePath) {
			return html.UnescapeString(m[1])
		}
	}
	return ""
}

// A room without a change feed says the list is unavailable, with no stream;
// a refused list refuses the focused pane.
func TestActivityPaneWithoutAList(t *testing.T) {
	off := get(readingApp(t, &fakeReading{floor: testFloor()}), "/t/v").Body.String()
	if !strings.Contains(off, "Recent activity is unavailable right now") || pulseStreamURL(off) != "" {
		t.Errorf("no-feed pane = %s", off)
	}
	refused := get(roomApp(t, pulseRoom(&fakeWatcher{pulseErr: domain.ErrUnauthorized})), "/t/v")
	if refused.Code != http.StatusUnauthorized {
		t.Errorf("refused status = %d, want %d", refused.Code, http.StatusUnauthorized)
	}
}

// The nav's activity door joins the current trail, opens a fresh one off the
// canvas, and shows only with a change feed.
func TestActivityDoor(t *testing.T) {
	plain := NewRoom(&fakeReading{floor: testFloor()}, "soul.demarkus.io", "/index.md")
	tests := []struct {
		name string
		room Room
		path string
		want string // "" ⇒ no door at all
	}{
		{"on the canvas", pulseRoom(&fakeWatcher{}), "/t/u", `<a class="nav-key nav-activity" href="/t/u/~/v"`},
		{"off the canvas", pulseRoom(&fakeWatcher{}), "/w/w.io/search?q=x", `<a class="nav-key nav-activity" href="/t/v"`},
		{"no change feed", plain, "/t/u", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := get(roomApp(t, tt.room), tt.path).Body.String()
			if tt.want == "" {
				if strings.Contains(body, "nav-activity") {
					t.Error("a room without a change feed shows the activity door")
				}
				return
			}
			if !strings.Contains(body, tt.want) {
				t.Errorf("%s lacks the activity door %q", tt.path, tt.want)
			}
		})
	}
}

// A new write in another world expands the list and only that write
// gets an accent. The initial list shows its common world just once.
func TestActivityListRefresh(t *testing.T) {
	t.Parallel()
	edits := []domain.Pulse{
		pulseOf(domain.OpPublish, "two", "/new.md", 1),
		pulseOf(domain.OpPublish, "one", "/a.md", 1),
		pulseOf(domain.OpAppend, "one", "/b.md", 2),
		pulseOf(domain.OpPublish, "one", "/c.md", 3),
		pulseOf(domain.OpPublish, "one", "/d.md", 4),
		pulseOf(domain.OpPublish, "one", "/e.md", 5),
	}
	earlier := edits[1:]
	live := &fakeWatcher{pulses: [][]domain.Pulse{earlier, earlier, edits}, pulseSignals: 1}
	app := roomApp(t, pulseRoom(live))
	first := get(app, "/t/v").Body.String()
	if strings.Count(first, `class="pulse-entry"`) != len(earlier) || strings.Count(first, `class="pulse-world">one</span>`) != 1 {
		t.Error("expected all initial entries with one shared world heading")
	}
	streamed := get(app, pulseStreamURL(first)).Body.String()
	if frames := strings.Count(streamed, `hx-target="find .pulse-list"`); frames != 2 {
		t.Errorf("got %d frames, want two", frames)
	}
	if strings.Count(streamed, `class="pulse-entry pulse-new"`) != 1 ||
		!strings.Contains(streamed, `class="pulse-entry pulse-new" data-op="publish" data-path="two/new.md"`) {
		t.Error("only the new write should be highlighted")
	}
}

func TestActivityDayAndCredit(t *testing.T) {
	first := pulseOf(domain.OpAppend, "w.io", "/notes/été-day.md", 3)
	first.At = time.Date(2026, 10, 30, 20, 15, 0, 0, time.FixedZone("EDT", -4*3600))
	first.User = ""
	second := pulseOf(domain.OpPublish, "w.io", "/notes/b.md", 4)
	second.At = first.At.Add(-time.Minute)
	second.Agent = ""
	last := pulseOf(domain.OpArchive, "w.io", "/notes/c.md", 2)
	last.User, last.Agent = "", ""
	list := pulseList([]domain.Pulse{first, second, last}, nil, activityTrail, 0)
	if len(list.Days) != 2 || list.Days[0].Day != "Saturday, 31 October 2026" || len(list.Days[0].Items) != 2 ||
		list.Days[1].Day != "Friday, 30 October 2026" || len(list.Days[1].Items) != 1 {
		t.Fatalf("UTC groups = %+v", list.Days)
	}
	a, b, c := list.Days[0].Items[0], list.Days[0].Items[1], list.Days[1].Items[0]
	if a.Clock != "00:15" || a.Stamp != "2026-10-31T00:15:00Z" || a.Title != "Été day" ||
		a.EditionURL != "/t/v/~/w.io/d/notes/%C3%A9t%C3%A9-day.md/v3" {
		t.Errorf("unexpected time or link: %+v", a)
	}
	if a.Person != "" || a.Agent != first.Agent || b.Person != second.User || b.Agent != "" || c.Person != "" || c.Agent != "" {
		t.Errorf("credit must come from each change: %+v", list)
	}
}

func TestActivityLabelsWithoutDocumentReads(t *testing.T) {
	for path, want := range map[string]string{
		"/adr/0014-reading-experience.md": "ADR 0014 · Reading experience",
		"/journal/2026-12-16.md":          "Journal · 16 December 2026",
		"/2026-12-16.md":                  "16 December 2026",
		"/case-studies/index.md":          "Case studies index",
		"/index.md":                       "w.io index",
		"/API_guide.md":                   "API guide",
		"/---.md":                         "---.md",
	} {
		if got := activityTitleFor(domain.Ref{World: "w.io", Path: path}); got != want {
			t.Errorf("title for %s = %q, want %q", path, got, want)
		}
	}
	svc := &fakeReading{floor: testFloor()}
	p := pulseOf(domain.OpPublish, "w.io", "/notes/field-guide.md", 3)
	p.User = "<b>no</b>@example.org"
	p.Agent = "<script>bad()</script>"
	room := NewRoom(svc, "w.io", "/index.md").WithLiveEditions(&fakeWatcher{pulses: [][]domain.Pulse{{p}}})
	body := get(roomApp(t, room), "/t/v").Body.String()
	if strings.Contains(body, p.User) || strings.Contains(body, p.Agent) || !strings.Contains(body, "&lt;b&gt;no&lt;/b&gt;") ||
		!strings.Contains(body, "&lt;script&gt;bad()&lt;/script&gt;") || !strings.Contains(body, ">Field guide</a>") {
		t.Error("expected the readable filename and both escaped credits")
	}
	for _, call := range svc.calls {
		if strings.HasPrefix(call, "Read") || strings.HasPrefix(call, "Browse") || strings.HasPrefix(call, "NameIndex") {
			t.Errorf("rendering a change caused a document or index lookup: %s", call)
		}
	}
}

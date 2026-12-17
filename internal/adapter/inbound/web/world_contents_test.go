package web

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func getWorldContents(t *testing.T, svc *fakeReading, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	readingApp(t, svc).ServeHTTP(rec, req)
	return rec
}

func TestWorldCardContents(t *testing.T) {
	svc := &fakeReading{floor: reportedFloor()}
	tr, err := parseTrail("u/~/team-a/d/index.md", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cards := worldCards(svc.floor, tr, 0)
	if cards[0].ExploreURL == "" || cards[0].MapURL != "/w/team-a/u" {
		t.Fatalf("missing world actions: %+v", cards[0])
	}
	for _, c := range cards[1:] {
		if c.ExploreURL != "" || c.MapURL != "" {
			t.Errorf("%s offers catalog actions", c.World)
		}
	}
	rec := getWorldContents(t, svc, cards[0].ExploreURL)
	if rec.Code != http.StatusOK || !slices.Equal(svc.calls, []string{"FloorCached"}) {
		t.Fatalf("GET %s = %d, reads = %v", cards[0].ExploreURL, rec.Code, svc.calls)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-section="plans" data-open="/t/u/~/team-a/d/plans/"`,
		`<span>plans</span><span>2</span>`, `<span>At root</span><span>2</span>`,
		`data-group="plans"`, `data-status="draft"`, `hx-get="/w/team-a/preview/plans/a.md"`,
		`href="/t/u/~/team-a/d/plans/b.md"`, `href="/t/u/~/team-a/d/index.md">Index`,
		`href="/w/team-a/u" class="map-open" data-map-world="team-a" hx-boost="false"`,
		`6 of 414 documents in this preview`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(body, `class="world-result"`) != 6 || strings.Contains(body, ".well-known") || strings.Contains(body, "<body") {
		t.Error("expected just the six reading links in a contents fragment")
	}
}

func TestWorldContentsOnlyForReadableWorldsOnThisFloor(t *testing.T) {
	const target = "/u/contents?idx=0&trail=u&world="
	for _, test := range []struct {
		name, url string
		err       error
		status    int
	}{
		{"portal", target + "remote.example.org", nil, 404},
		{"unreadable", target + "old-world", nil, 404},
		{"unknown", target + "unknown", nil, 404},
		{"document pane", "/u/contents?trail=team-a/d/index.md&world=team-a", nil, 400},
		{"world map pane", "/u/contents?trail=team-a/u/&world=team-a", nil, 400},
		{"bad trail", "/u/contents?world=team-a", nil, 400},
		{"revoked", target + "team-a", domain.ErrUnauthorized, 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc := &fakeReading{floor: atlasFloor(), floorErr: test.err}
			rec := getWorldContents(t, svc, test.url)
			if rec.Code != test.status || strings.Contains(rec.Body.String(), "Plan A") {
				t.Errorf("response %d, want %d and no catalog", rec.Code, test.status)
			}
			if len(svc.calls) > 0 && !slices.Equal(svc.calls, []string{"FloorCached"}) {
				t.Errorf("unexpected reads %v", svc.calls)
			}
		})
	}
	svc := &fakeReading{floor: testFloor()}
	if rec := get(readingApp(t, svc), target+"team-a"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/t/u" || len(svc.calls) != 0 {
		t.Errorf("standalone navigation returned %d, reads %v", rec.Code, svc.calls)
	}
}

func TestWorldContentsSmallCatalog(t *testing.T) {
	tr := floorTestDraw().trail
	f := testFloor()
	w := &f.Worlds[0]
	w.Docs = []domain.FloorDoc{{Path: "/.well-known/machinery.md"}}
	if c := worldCards(f, tr, 0)[0]; c.ExploreURL != "" || c.MapURL != "" {
		t.Fatal("empty world offers catalog actions")
	}
	w.Docs = append(w.Docs, domain.FloorDoc{Path: "/notes.md"}, domain.FloorDoc{Path: "/extra.md", Title: "<script>unsafe</script>", Status: `draft" autofocus="`})
	body := getWorldContents(t, &fakeReading{floor: f}, worldContentsURL(w.World.Name, tr, 0)).Body.String()
	for _, bad := range []string{`class="world-groups"`, "in this preview", ">Index</a>", "machinery", "<script>", `draft" autofocus=`} {
		if strings.Contains(body, bad) {
			t.Errorf("unexpected %q on root-only world", bad)
		}
	}
	if !strings.Contains(body, ">notes</a>") || !strings.Contains(body, "&lt;script&gt;unsafe") {
		t.Error("missing filename fallback or escaped title")
	}
}

func connectedFloor() domain.Floor {
	floor := atlasFloor()
	peer := testFloor().Worlds[0]
	peer.World.Name = "studio"
	floor.Worlds = append(floor.Worlds, peer)
	for _, name := range []string{"studio", "studio", "unlisted", "old-world"} {
		floor.Edges = append(floor.Edges, domain.Edge{From: domain.Ref{World: "team-a"}, To: domain.Ref{World: name}})
	}
	return floor
}

func TestWorldCardConnections(t *testing.T) {
	floor := connectedFloor()
	tr := floorTestDraw().trail
	want := []cardLink{{Label: "Hub", URL: "/t/u/~/studio/d/", Hint: "Links to studio"}}
	if got := linkedWorlds("team-a", floor, tr); !slices.Equal(got, want) {
		t.Errorf("linked worlds = %+v, want one readable neighbour", got)
	}
	want = []cardLink{{Label: "Team Hub", URL: "/t/u/~/team-a/d/", Hint: "Linked from team-a"}}
	if got := linkedWorlds("studio", floor, tr); !slices.Equal(got, want) {
		t.Errorf("incoming = %+v", got)
	}
	floor.Edges = append(floor.Edges, domain.Edge{From: domain.Ref{World: "studio"}, To: domain.Ref{World: "team-a"}})
	want[0].Hint = "Links both ways with team-a"
	if got := linkedWorlds("studio", floor, tr); !slices.Equal(got, want) {
		t.Errorf("mutual = %+v", got)
	}
}

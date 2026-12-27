package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
)

// inWorldSvc is a reading fake whose world publishes its own branding under
// /.well-known/library/.
func inWorldSvc(logoBody string) *fakeReading {
	return &fakeReading{
		doc: domain.Document{Title: "X", Path: "/x.md", HTML: "<p>x</p>"},
		raws: map[string]domain.RawDocument{
			WorldBrandDoc:  {Body: "# Branding\n\nThis world's identity.\n\n```yaml\nname: Soul Room\n```\n"},
			WorldBrandCSS:  {Body: "# Stylesheet\n\nTokens.\n\n```css\n:root { --paper: #abcdef; }\n```\n"},
			WorldBrandLogo: {Body: logoBody},
		},
	}
}

// fencedLogo wraps bytes the way a published logo.md carries them.
func fencedLogo(lang, info, content string) string {
	return fencedDoc{Title: "Logo", Summary: "The mark.", Fence: fence{Lang: lang, Info: info, Content: content}}.markdown()
}

func inWorldApp(t *testing.T, svc *fakeReading) (*echo.Echo, *WorldBrands) {
	t.Helper()
	app := echo.New()
	view, err := NewView()
	if err != nil {
		t.Fatalf("NewView: %v", err)
	}
	branding, err := ThemeRoutes(app, ThemeManifest{Name: "ACME Brain"})
	if err != nil {
		t.Fatalf("ThemeRoutes: %v", err)
	}
	brands := NewWorldBrands(svc)
	app.Renderer = view.WithBranding(branding).WithWorldBrands(brands)
	WorldThemeRoutes(app, branding, brands)
	RoomRoutes(app, NewRoom(svc, "soul.demarkus.io", "/index.md").WithBranding(branding).WithWorldBrands(brands))
	return app, brands
}

func TestInWorldBrandingRendersAndServes(t *testing.T) {
	svc := inWorldSvc("# Logo\n\nThe mark.\n\n```svg\n<svg xmlns='http://www.w3.org/2000/svg'/>\n```\n")
	app, _ := inWorldApp(t, svc)
	rec := get(app, "/t/soul.demarkus.io/d/x.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>X — Soul Room</title>",
		`<img src="/theme/worlds/soul.demarkus.io/logo"`,
		`<link rel="stylesheet" href="/theme/worlds/soul.demarkus.io/site.css">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	rec = get(app, "/theme/worlds/soul.demarkus.io/site.css")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "#abcdef") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") {
		t.Errorf("css: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	rec = get(app, "/theme/worlds/soul.demarkus.io/logo")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "svg") || strings.Contains(rec.Body.String(), "```") {
		t.Errorf("logo: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

// A pane outside any world is branded by the room, so a world named like its
// label cannot dress it; the nav still names the pane.
func TestPlacesOutsideAWorldKeepTheRoomBrand(t *testing.T) {
	tests := []struct{ name, label, path string }{
		{"the floor", "universe", "/t/u"},
		{"recent activity", activityLabel, "/t/v"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := inWorldSvc("# Logo\n\nThe mark.\n\n```svg\n<svg xmlns='http://www.w3.org/2000/svg'/>\n```\n")
			svc.rawsWorld, svc.floor = tt.label, testFloor()
			app, _ := inWorldApp(t, svc)
			body := get(app, tt.path).Body.String()
			if strings.Contains(body, "Soul Room") || strings.Contains(body, "/theme/worlds/") {
				t.Errorf("the world %q branded %s", tt.label, tt.path)
			}
			if want := `<span class="world">` + tt.label + `</span>`; !strings.Contains(body, want) {
				t.Errorf("nav lacks %q", want)
			}
		})
	}
}

// The floor's error page is the room's too, and still names what it could not reach.
func TestFloorErrorKeepsTheRoomBrand(t *testing.T) {
	svc := inWorldSvc("")
	svc.rawsWorld, svc.floorErr = "universe", errors.New("dial failed")
	app, _ := inWorldApp(t, svc)
	rec := get(app, "/t/u")
	body := rec.Body.String()
	if rec.Code != http.StatusBadGateway || !strings.Contains(body, "could not reach universe.") {
		t.Errorf("status = %d, body = %s", rec.Code, body)
	}
	if strings.Contains(body, "Soul Room") {
		t.Error("the world named universe branded the floor's error page")
	}
}

func TestInWorldLogoBase64(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	body := fencedLogo("base64", "image/png", base64.StdEncoding.EncodeToString(png))
	app, _ := inWorldApp(t, inWorldSvc(body))
	rec := get(app, "/theme/worlds/soul.demarkus.io/logo")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() != len(png) {
		t.Errorf("png logo: %d %q %d bytes", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
}

func TestInWorldBrandingAbsentFallsBack(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "X", Path: "/x.md", HTML: "<p>x</p>"}, raws: map[string]domain.RawDocument{}}
	app, brands := inWorldApp(t, svc)
	rec := get(app, "/t/soul.demarkus.io/d/x.md")
	if !strings.Contains(rec.Body.String(), "<title>X — ACME Brain</title>") {
		t.Error("room brand missing when the world declares none")
	}
	if rec = get(app, "/theme/worlds/soul.demarkus.io/logo"); rec.Code != http.StatusNotFound {
		t.Errorf("absent logo: status %d", rec.Code)
	}
	// Absence is cached: the anchor doc is read once per TTL, not per render.
	svc.trackRaw = true
	svc.calls = nil
	get(app, "/t/soul.demarkus.io/d/x.md")
	for _, call := range svc.calls {
		if strings.HasPrefix(call, "Raw ") {
			t.Errorf("cached absence re-read the anchor: %v", svc.calls)
		}
	}
	if _, ok := brands.For(context.Background(), "soul.demarkus.io"); ok {
		t.Error("unbranded world reported a brand")
	}
}

func TestWorldBrandsCacheTTLAndInvalidate(t *testing.T) {
	svc := inWorldSvc("")
	brands := NewWorldBrands(svc)
	now := time.Unix(0, 0)
	brands.now = func() time.Time { return now }
	reads := func() int {
		n := 0
		for _, c := range svc.calls {
			if strings.HasPrefix(c, "Raw") {
				n++
			}
		}
		return n
	}
	svc.trackRaw = true
	brands.For(context.Background(), "w")
	brands.For(context.Background(), "w")
	if got := reads(); got != 3 {
		t.Errorf("reads after two resolves = %d, want 3 (one load)", got)
	}
	now = now.Add(worldBrandTTL + time.Second)
	brands.For(context.Background(), "w")
	if got := reads(); got != 6 {
		t.Errorf("reads after TTL = %d, want 6", got)
	}
	brands.Invalidate("w")
	brands.For(context.Background(), "w")
	if got := reads(); got != 9 {
		t.Errorf("reads after invalidate = %d, want 9", got)
	}
}

func TestFirstFenceAndWrap(t *testing.T) {
	body := fencedLogo("base64", "image/png", "AAAA\nBBBB")
	got, ok := firstFence(body)
	want := fence{Lang: "base64", Info: "image/png", Content: "AAAA\nBBBB"}
	if !ok || got != want {
		t.Errorf("round trip: %+v ok=%v, want %+v", got, ok, want)
	}
	if _, ok := firstFence("# No fence\n\nplain text"); ok {
		t.Error("matched a fence in plain text")
	}
	if asset := decodeLogo("```svg\n" + strings.Repeat("x", worldBrandMaxBytes+1) + "\n```"); asset != nil {
		t.Error("oversized logo accepted")
	}
}

func TestInWorldLogoRejectsActiveOrMislabeledContent(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	tests := []struct {
		name string
		body string
	}{
		{name: "html as base64", body: fencedLogo("base64", "text/html", base64.StdEncoding.EncodeToString([]byte("<html><script>alert(1)</script>")))},
		{name: "svg with script", body: fencedLogo("svg", "", "<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>")},
		{name: "svg with event handler", body: fencedLogo("svg", "", "<svg xmlns='http://www.w3.org/2000/svg' onload='alert(1)'/>")},
		{name: "svg with external reference", body: fencedLogo("svg", "", "<svg xmlns='http://www.w3.org/2000/svg'><image href='https://evil.example/x.png'/></svg>")},
		{name: "svg declared as png", body: fencedLogo("base64", "image/png", base64.StdEncoding.EncodeToString([]byte("<svg xmlns='http://www.w3.org/2000/svg'/>")))},
		{name: "png declared as svg", body: fencedLogo("base64", "image/svg+xml", base64.StdEncoding.EncodeToString(png))},
		{name: "unsupported type", body: fencedLogo("base64", "application/pdf", base64.StdEncoding.EncodeToString([]byte("%PDF-1.4")))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if asset := decodeLogo(tt.body); asset != nil {
				t.Errorf("accepted as %s", asset.ctype)
			}
		})
	}
	if asset := decodeLogo(fencedLogo("base64", "", base64.StdEncoding.EncodeToString(png))); asset == nil || asset.ctype != "image/png" {
		t.Errorf("undeclared png: %+v", asset)
	}
}

func TestWorldAssetsServeHardened(t *testing.T) {
	svc := inWorldSvc("# Logo\n\nMark.\n\n```svg\n<svg xmlns='http://www.w3.org/2000/svg'/>\n```\n")
	app, _ := inWorldApp(t, svc)
	for _, path := range []string{"/theme/worlds/soul.demarkus.io/logo", "/theme/worlds/soul.demarkus.io/site.css"} {
		rec := get(app, path)
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", path)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") {
			t.Errorf("%s: CSP = %q", path, csp)
		}
	}
}

func TestFenceSurvivesBackticksInContent(t *testing.T) {
	css := "/* a ``` in a comment */\n:root { --x: 1; }\n````\nstill css"
	body := fencedDoc{Title: "Stylesheet", Summary: "s", Fence: fence{Lang: "css", Content: css}}.markdown()
	got, ok := firstFence(body)
	if !ok || got.Lang != "css" || got.Content != css {
		t.Errorf("round trip lost content: ok=%v %+v", ok, got)
	}
}

func TestBrandingNameSurvivesYAMLFolding(t *testing.T) {
	long := strings.Repeat("A very long brand name ", 8) + "end"
	body := fencedDoc{Title: "Branding", Summary: "s", Fence: fence{Lang: "yaml", Content: brandingYAML(brandingForm{name: long})}}.markdown()
	svc := &fakeReading{raws: map[string]domain.RawDocument{WorldBrandDoc: {Body: body}}}
	b, ok := NewWorldBrands(svc).For(context.Background(), "w")
	if !ok || b.Name != long {
		t.Errorf("name = %q, ok=%v", b.Name, ok)
	}
}

func TestInWorldTokensPrecedeTheStylesheet(t *testing.T) {
	// The fixture's stylesheet sets --paper: #abcdef; the tokens set a
	// different value, so the served order is visible.
	svc := inWorldSvc("")
	svc.raws[WorldBrandDoc] = domain.RawDocument{Body: fencedDoc{
		Title: "Branding", Summary: "s",
		Fence: fence{Lang: "yaml", Content: "name: Soul Room\ntheme:\n  paper: \"#123456\"\n"},
	}.markdown()}
	app, brands := inWorldApp(t, svc)
	rec := get(app, "/theme/worlds/soul.demarkus.io/site.css")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("world sheet: %d %q", rec.Code, body)
	}
	tokens, sheet := strings.Index(body, "#123456"), strings.Index(body, "#abcdef")
	if tokens < 0 || sheet < 0 || sheet < tokens {
		t.Errorf("stylesheet did not follow the tokens: %q", body)
	}
	desk := brands.Desk(t.Context(), "soul.demarkus.io")
	if desk.Tokens["paper"] != "#123456" || strings.Contains(desk.CSS, "#123456") {
		t.Errorf("desk mixed tokens into the stylesheet field: %+v", desk)
	}
}

func TestInWorldUnsafeTokensAreDropped(t *testing.T) {
	svc := inWorldSvc("")
	svc.raws[WorldBrandDoc] = domain.RawDocument{Body: fencedDoc{
		Title: "Branding", Summary: "s",
		Fence: fence{Lang: "yaml", Content: "name: Soul Room\ntheme:\n  paper: \"#fff} body{display:none\"\n"},
	}.markdown()}
	app, _ := inWorldApp(t, svc)
	body := get(app, "/theme/worlds/soul.demarkus.io/site.css").Body.String()
	if strings.Contains(body, "display:none") {
		t.Errorf("unsafe token reached the served sheet: %q", body)
	}
	if strings.TrimSpace(body) != ":root { --paper: #abcdef; }" {
		t.Errorf("dropping the tokens changed the stylesheet: %q", body)
	}
}

// A change hint to a branding document drops the cached brands at once, under
// any spelling of the world; a hint elsewhere keeps them, a resync does not.
func TestWorldBrandsApplyChange(t *testing.T) {
	tests := []struct {
		name     string
		change   domain.Change
		reloaded bool
	}{
		{"branding document", domain.Change{World: "w.example:6309", Path: WorldBrandDoc}, true},
		{"stylesheet", domain.Change{World: "w.example:6309", Path: WorldBrandCSS}, true},
		{"resync", domain.Change{World: "w.example:6309", Resync: true}, true},
		{"another world", domain.Change{World: "other.example:6309", Resync: true}, false},
		{"another document", domain.Change{World: "w.example:6309", Path: "/notes/x.md"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := inWorldSvc("")
			svc.trackRaw = true
			brands := NewWorldBrands(svc)
			brands.For(context.Background(), "w.example")
			loaded := len(svc.calls)

			brands.ApplyChange(tt.change)
			brands.For(context.Background(), "w.example")

			if got := len(svc.calls) > loaded; got != tt.reloaded {
				t.Errorf("reloaded = %v, want %v", got, tt.reloaded)
			}
		})
	}
}

// An expired brand whose reload fails keeps the last good one, so a branding
// write during a broker blip does not drop the world's identity.
func TestWorldBrandsApplyChangeKeepsTheLastGoodBrand(t *testing.T) {
	svc := inWorldSvc("")
	brands := NewWorldBrands(svc)
	if brand, ok := brands.For(context.Background(), "w"); !ok || brand.Name != "Soul Room" {
		t.Fatalf("first load = %+v, %v", brand, ok)
	}
	brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
	svc.raws, svc.err = nil, errors.New("broker: timeout")
	if brand, ok := brands.For(context.Background(), "w"); !ok || brand.Name != "Soul Room" {
		t.Errorf("after a failed reload = %+v, %v; want the last good brand", brand, ok)
	}
}

// holdFirstRaw holds reads until release closes, after signalling the first.
type holdFirstRaw struct {
	rawReader
	start   func()
	release chan struct{}
}

func (h holdFirstRaw) Raw(ctx context.Context, world, path string) (domain.RawDocument, error) {
	h.start()
	<-h.release
	return h.rawReader.Raw(ctx, world, path)
}

// A load in flight when a branding change lands stores its result expired,
// so the next request reloads rather than serving what the change replaced.
func TestWorldBrandsLoadAcrossAChangeStaysExpired(t *testing.T) {
	svc := inWorldSvc("")
	svc.trackRaw = true
	started, release := make(chan struct{}), make(chan struct{})
	brands := NewWorldBrands(holdFirstRaw{rawReader: svc, start: sync.OnceFunc(func() { close(started) }), release: release})
	loaded := make(chan struct{})
	go func() {
		brands.For(context.Background(), "w")
		close(loaded)
	}()

	<-started
	brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
	close(release)
	<-loaded

	reads := len(svc.calls)
	brands.For(context.Background(), "w")
	if len(svc.calls) == reads {
		t.Error("served the load that raced the change; want a reload")
	}
}

// A followed world's brand is kept far longer, except where that would pin
// something wrong: just after a change, after a reload that failed, and once
// its changes stop arriving.
func TestWorldBrandsKeepLongerWithChangeHints(t *testing.T) {
	const oneLoad = 3 // branding.md, the stylesheet and the logo
	svc := inWorldSvc("")
	svc.trackRaw = true
	following := true
	brands := NewWorldBrands(svc).WithChangeHints(func(world string) bool { return following && world == "w" })
	now := time.Unix(0, 0)
	brands.now = func() time.Time { return now }
	reads := func(after time.Duration) int {
		now = now.Add(after)
		before := len(svc.calls)
		if brand, ok := brands.For(t.Context(), "w"); !ok || brand.Name != "Soul Room" {
			t.Fatalf("at %v: brand = %+v, %v", now.Unix(), brand, ok)
		}
		return len(svc.calls) - before
	}
	step := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d reads, want %d", what, got, want)
		}
	}

	step("first request", reads(0), oneLoad)
	step("minutes later", reads(worldBrandFollowedTTL-time.Second), 0)
	step("past the long TTL", reads(time.Second), oneLoad)

	brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
	step("after a change", reads(time.Second), oneLoad)
	step("a minute after the change", reads(worldBrandTTL), oneLoad)
	step("once settled", reads(worldBrandTTL), oneLoad)
	step("minutes after settling", reads(worldBrandFollowedTTL-time.Second), 0)

	following = false
	step("its feed went down", reads(0), oneLoad)
	step("a minute without a feed", reads(worldBrandTTL), oneLoad)
	following = true
	step("its feed came back", reads(worldBrandTTL), 0)
	step("past the long TTL again", reads(worldBrandFollowedTTL), oneLoad)

	published := svc.raws
	svc.raws, svc.err = nil, errors.New("broker: timeout")
	step("a failed reload", reads(worldBrandFollowedTTL), 1)
	svc.raws, svc.err = published, nil
	step("a minute after the failure", reads(worldBrandTTL), oneLoad)
}

// One page's parallel requests share a load; another reader's do not, and
// neither does a request made after a change the load may have missed.
func TestWorldBrandsShareOneLoadPerReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raws := &brandRaws{modes: map[string]brandMode{"w": brandStuck}, free: make(chan struct{})}
		brands := NewWorldBrands(raws)
		var requests sync.WaitGroup
		request := func(reader string, n int) {
			for range n {
				requests.Go(func() {
					if _, ok := brands.For(port.WithReader(t.Context(), reader), "w"); !ok {
						t.Errorf("reader %s got no brand", reader)
					}
				})
			}
			synctest.Wait()
		}
		request("ann", 8)
		if n := raws.reads.Load(); n != 1 {
			t.Errorf("8 requests by one reader started %d loads, want 1", n)
		}
		request("bob", 1)
		if n := raws.reads.Load(); n != 2 {
			t.Errorf("a second reader: %d loads, want 2", n)
		}
		brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
		request("ann", 1)
		if n := raws.reads.Load(); n != 3 {
			t.Errorf("a request after a change: %d loads, want 3", n)
		}
		close(raws.free)
		requests.Wait()
	})
}

// A request waiting on another's load leaves at its own deadline, with the
// last good brand when there is one.
func TestWorldBrandsWaitersKeepTheirDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raws := &brandRaws{modes: map[string]brandMode{"w": brandLogo}, free: make(chan struct{})}
		brands := NewWorldBrands(raws)
		if _, ok := brands.For(t.Context(), "w"); !ok {
			t.Fatal("first load got no brand")
		}
		raws.set("w", brandStuck)
		brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
		var loading sync.WaitGroup
		loading.Go(func() { brands.For(t.Context(), "w") })
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, ok := brands.For(ctx, "w"); !ok {
			t.Error("the waiting request lost the last good brand")
		}
		if waited := time.Since(start); waited != 100*time.Millisecond {
			t.Errorf("waited %v, want its 100ms deadline", waited)
		}
		close(raws.free)
		loading.Wait()
	})
}

// hangingRaw holds a read until its reader gives up, once per hang.
type hangingRaw struct {
	rawReader
	hang atomic.Bool
}

func (h *hangingRaw) Raw(ctx context.Context, world, path string) (domain.RawDocument, error) {
	if h.hang.Swap(false) {
		<-ctx.Done()
		return domain.RawDocument{}, ctx.Err()
	}
	return h.rawReader.Raw(ctx, world, path)
}

// A reader who leaves takes their load along, so those who waited on it load
// for themselves: not a world without a brand, nor the one a change replaced.
func TestWorldBrandsReloadWhenTheLoaderLeaves(t *testing.T) {
	for _, cached := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			svc := inWorldSvc("")
			raws := &hangingRaw{rawReader: svc}
			brands := NewWorldBrands(raws)
			if cached {
				brands.For(t.Context(), "w")
				svc.raws[WorldBrandDoc] = domain.RawDocument{Body: "```yaml\nname: New Room\n```\n"}
				brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
			}
			want, _ := NewWorldBrands(svc).For(t.Context(), "w")
			raws.hang.Store(true)
			leaving, leave := context.WithCancel(t.Context())
			var requests sync.WaitGroup
			requests.Go(func() { brands.For(leaving, "w") })
			synctest.Wait()
			requests.Go(func() {
				if brand, ok := brands.For(t.Context(), "w"); !ok || brand.Name != want.Name {
					t.Errorf("cached before = %v: the waiting request got %+v, %v; want %q", cached, brand, ok, want.Name)
				}
			})
			synctest.Wait()
			leave()
			requests.Wait()
		})
	}
}

// A logo read that runs out of time keeps the old brand for itself: a page
// that waited on it still reads the new one.
func TestWorldBrandsReloadWhenTheLoaderTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := inWorldSvc("")
		raws := &hangingRaw{rawReader: svc}
		brands := NewWorldBrands(raws)
		old, _ := brands.For(t.Context(), "w")
		svc.raws[WorldBrandDoc] = domain.RawDocument{Body: "```yaml\nname: New Room\n```\n"}
		brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
		raws.hang.Store(true)
		short, cancel := context.WithTimeout(t.Context(), floorLogoBudget)
		defer cancel()
		var requests sync.WaitGroup
		requests.Go(func() {
			if brand, _ := brands.For(short, "w"); brand.Name != old.Name {
				t.Errorf("the timed out request got %q, want the last good %q", brand.Name, old.Name)
			}
		})
		synctest.Wait()
		requests.Go(func() {
			if brand, _ := brands.For(t.Context(), "w"); brand.Name != "New Room" {
				t.Errorf("the waiting request got %q, want the new brand", brand.Name)
			}
		})
		requests.Wait()
	})
}

// Anyone signed in can post a save for any world name, so the record of a
// change goes once no brand depends on it any more.
func TestWorldBrandsForgetOldChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		brands := NewWorldBrands(inWorldSvc(""))
		for _, world := range []string{"a", "b", "c"} {
			brands.Invalidate(world)
		}
		time.Sleep(worldBrandSettle)
		brands.Invalidate("d")
		if _, kept := brands.changes["d"]; !kept || len(brands.changes) != 1 {
			t.Errorf("changes = %v, want the recent one alone", brands.changes)
		}
	})
}

// A load outliving the record of a change it missed would pass for fresh.
func TestWorldBrandsKeepAChangeWhileALoadRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raws := &brandRaws{modes: map[string]brandMode{"w": brandStuck}, free: make(chan struct{})}
		brands := NewWorldBrands(raws)
		var loading sync.WaitGroup
		loading.Go(func() { brands.For(t.Context(), "w") })
		synctest.Wait()
		brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
		time.Sleep(worldBrandSettle)
		brands.Invalidate("other")
		close(raws.free)
		loading.Wait()
		if brand := brands.byWorld["w"]; !brand.loaded.IsZero() {
			t.Error("a load from before the change was kept as fresh")
		}
	})
}

// slowRaw reads at once but hands one reader the answer only once let go.
type slowRaw struct {
	rawReader
	reader string
	answer chan struct{}
}

func (r slowRaw) Raw(ctx context.Context, world, path string) (domain.RawDocument, error) {
	raw, err := r.rawReader.Raw(ctx, world, path)
	if port.ReaderKey(ctx) == r.reader {
		<-r.answer
	}
	return raw, err
}

// A slow load that read the old brand does not replace the new one another
// reader loaded meanwhile, which is what a failing world falls back on.
func TestWorldBrandsKeepWhatWasLoadedAfterAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := inWorldSvc("")
		ann, bob := port.WithReader(t.Context(), "ann"), port.WithReader(t.Context(), "bob")
		raws := slowRaw{rawReader: svc, reader: port.ReaderKey(bob), answer: make(chan struct{})}
		brands := NewWorldBrands(raws)
		var slow sync.WaitGroup
		slow.Go(func() { brands.For(bob, "w") })
		synctest.Wait()
		svc.raws[WorldBrandDoc] = domain.RawDocument{Body: "```yaml\nname: New Room\n```\n"}
		brands.ApplyChange(domain.Change{World: "w", Path: WorldBrandDoc})
		brands.For(ann, "w")
		close(raws.answer)
		slow.Wait()

		svc.raws, svc.err = nil, errors.New("broker: timeout")
		if brand, ok := brands.For(ann, "w"); !ok || brand.Name != "New Room" {
			t.Errorf("after the slow load = %+v, %v; want New Room", brand, ok)
		}
	})
}

// Anyone can ask for any world, so names without branding do not pile up.
func TestWorldBrandsForgetWorldsWithoutBranding(t *testing.T) {
	svc := inWorldSvc("")
	brands := NewWorldBrands(svc)
	now := time.Unix(0, 0)
	brands.now = func() time.Time { return now }
	if _, ok := brands.For(t.Context(), "w"); !ok {
		t.Fatal("the branded world got no brand")
	}
	svc.raws = nil
	for i := range 50 {
		if _, ok := brands.For(t.Context(), fmt.Sprintf("made-up-%d", i)); ok {
			t.Fatal("a made-up world got a brand")
		}
	}
	now = now.Add(worldBrandTTL)
	brands.For(t.Context(), "last")
	if _, kept := brands.byWorld["w"]; !kept || len(brands.byWorld) != 2 {
		t.Errorf("%d worlds cached, want the branded one and the last", len(brands.byWorld))
	}
}

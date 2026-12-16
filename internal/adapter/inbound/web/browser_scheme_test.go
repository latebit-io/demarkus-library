//go:build browser && unix

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The nav switch repaints the page in place, diagrams included; the choice
// outlives a full load; and a world whose theme forces a scheme hides it.
func TestBrowserSchemeSwitch(t *testing.T) {
	const page = `<pre class="chroma"><code><span class="line"><span class="cl">x</span></span></code></pre>` +
		`<pre><code class="language-mermaid">graph TD; A-->B;</code></pre><p><a href="mark://dark.io/d.md">dark</a></p>`
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/a.md": {Title: "A", Path: "/a.md", HTML: page},
			"/d.md": {Title: "D", Path: "/d.md", HTML: "<p>d</p>"},
		},
		raws:      forcedDarkWorld(),
		rawsWorld: "dark.io",
	}
	app, _ := inWorldApp(t, svc)
	app.Use(CSRFMiddleware(false)) // the htmx post must pass it like the form does
	// A refused save is held until the test releases it, so each step sees
	// the page while the post is in flight rather than racing a timer.
	var refuse atomic.Bool
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	app.Pre(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if c.Request().URL.Path != "/scheme" || !refuse.Load() {
				return next(c)
			}
			arrived <- struct{}{}
			select {
			case <-release:
			case <-c.Request().Context().Done():
			case <-time.After(5 * time.Second): // a failed test must not hang the server's close
			}
			return echo.NewHTTPError(http.StatusInternalServerError, "refused")
		}
	})
	held := func(step string) {
		t.Helper()
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the switch never posted", step)
		}
	}
	refuseNow := func() {
		t.Helper()
		select {
		case release <- struct{}{}:
		case <-time.After(5 * time.Second):
			t.Fatal("the held post was gone before its release")
		}
	}
	SchemeRoutes(app, CookieConfig{})
	srv := browserServer(t, app)
	b := launchBrowser(t)
	b.emulateScheme(t, "light")

	const codeBg = `getComputedStyle(document.querySelector(".pane.focused pre.chroma")).backgroundColor`
	const darkFill = mermaidDarkFill
	const darkPage = codeBg + ` === "rgb(13, 17, 23)" && ` + darkFill
	const switchHidden = `document.querySelector("nav form.scheme").hidden`

	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	b.waitFor(t, codeBg+` === "rgb(255, 255, 255)" && !`+darkFill)
	if b.eval(t, switchHidden) != false {
		t.Fatal("the switch is hidden in a room that follows the reader")
	}
	// On auto, the OS turning dark re-themes the diagram too.
	b.emulateScheme(t, "dark")
	b.waitFor(t, darkPage)
	b.emulateScheme(t, "light")
	b.waitFor(t, codeBg+` === "rgb(255, 255, 255)" && !`+darkFill)
	b.eval(t, "window.__stayed = true")

	x, y := b.centre(t, "button.nav-menu")
	b.click(t, x, y)
	x, y = b.centre(t, `nav form.scheme button[value="dark"]`)
	b.click(t, x, y)
	b.waitFor(t, darkPage)
	if b.eval(t, `window.__stayed === true && document.querySelector('nav form.scheme [aria-pressed="true"]').value`) != "dark" {
		t.Fatal("switching reloaded the page or left another choice pressed")
	}

	waitForCookie(t, b, srv.URL, schemeCookie, "dark")
	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	b.waitFor(t, `document.documentElement.dataset.scheme === "dark" && `+darkPage)

	// A save the server refuses is taken back now, not at the next full load.
	refuse.Store(true)
	x, y = b.centre(t, "button.nav-menu")
	b.click(t, x, y)
	x, y = b.centre(t, `nav form.scheme button[value="light"]`)
	b.click(t, x, y)
	held("attached form")
	b.waitFor(t, `document.documentElement.dataset.scheme === "light"`)
	refuseNow()
	b.waitFor(t, `document.documentElement.dataset.scheme === "dark" && `+
		`document.querySelector('nav form.scheme [aria-pressed="true"]').value === "dark"`)
	// Also when the form is gone by the time the refusal lands, as when a
	// navigation swaps the nav out mid-request.
	x, y = b.centre(t, `nav form.scheme button[value="light"]`)
	b.click(t, x, y)
	held("detached form")
	b.waitFor(t, `document.documentElement.dataset.scheme === "light"`)
	b.eval(t, `document.querySelector("nav form.scheme").remove()`)
	refuseNow()
	b.waitFor(t, `document.documentElement.dataset.scheme === "dark"`)
	refuse.Store(false)

	// Another tab saved light: the next boosted page follows the saved choice,
	// though this world's theme then hides the switch.
	b.call(t, "Network.setCookie", map[string]any{"name": schemeCookie, "value": "light", "url": srv.URL})
	x, y = b.centre(t, `.pane.focused .doc-body a[href^="/t/"]`)
	b.click(t, x, y)
	b.waitFor(t, `location.pathname.endsWith("/d.md") && `+switchHidden+
		` && document.documentElement.dataset.scheme === "light"`)
}

// waitForCookie polls the browser's jar: the switch saves in the background.
func waitForCookie(t *testing.T, b *cdp, url, name, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var jar struct {
			Cookies []struct{ Name, Value string } `json:"cookies"`
		}
		if err := json.Unmarshal(b.call(t, "Network.getCookies", map[string]any{"urls": []string{url}}), &jar); err != nil {
			t.Fatalf("decode cookies: %v", err)
		}
		for _, ck := range jar.Cookies {
			if ck.Name == name && ck.Value == want {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("cookie %s never became %q", name, want)
}

// Keep the brand, search and menu within reach on narrow screens.
func TestBrowserNavFitsNarrowScreen(t *testing.T) {
	srv := browserServer(t, roomApp(t, librarianRoom(&fakeLibrarian{}).WithPaneScroll()))
	b := launchBrowser(t)
	for _, width := range []int{360, 480} {
		b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": 800, "deviceScaleFactor": 1, "mobile": false})
		b.navigate(t, srv.URL+"/t/u/~/a")
		off := b.eval(t, `(() => { const edge = document.querySelector("nav").getBoundingClientRect().right;
			return [...document.querySelectorAll("nav > *")].filter(el => el.getClientRects().length)
				.filter(el => el.getBoundingClientRect().right > edge + 0.5).map(el => el.className || el.tagName); })()`)
		if got, ok := off.([]any); !ok || len(got) != 0 {
			t.Errorf("nav items past the right edge at %dpx: %v", width, off)
		}
	}
}

// A long identifier can appear in the title, prose and inline code of the
// same note. None should make its pane scroll sideways once the fonts settle.
func TestBrowserReadingPaneFitsLongText(t *testing.T) {
	id := strings.Repeat("longIdentifier", 16)
	svc := &fakeReading{docs: map[string]domain.Document{
		"/index.md": {Path: "/index.md", Title: "Start", HTML: "<p>Start here.</p>"},
		"/note.md":  {Path: "/note.md", Title: id, HTML: "<p>" + id + "</p><p><code>" + id + "</code></p>"},
	}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			b.emulateScheme(t, scheme)
			b.navigate(t, srv.URL+"/t/w.io/d/index.md/~/w.io/d/note.md")
			b.waitFor(t, `document.querySelector("nav .brand-mark use").getBBox().width > 0`)
			b.eval(t, `document.fonts.ready.then(() => true)`)
			if missing := b.eval(t, `(() => {
				const loaded = new Set([...document.fonts].filter(f => f.status === "loaded").map(f => f.family.replaceAll('"', "")));
				return ["Newsreader", "Literata", "Instrument Sans", "IBM Plex Mono"].filter(f => !loaded.has(f)).join(", ");
			})()`); missing != "" {
				t.Errorf("missing reading room fonts: %v", missing)
			}
			for _, sel := range []string{".pane.focused", ".pane.focused .pane-head", ".pane.focused .doc-body"} {
				if b.eval(t, `(() => { const el = document.querySelector("`+sel+`"); return el && el.clientWidth > 0 && el.scrollWidth <= el.clientWidth + 1 })()`) != true {
					t.Errorf("long text does not fit %s", sel)
				}
			}
		})
	}
}

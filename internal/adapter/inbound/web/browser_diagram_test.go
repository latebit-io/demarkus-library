//go:build browser && unix

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// A rendered mermaid diagram pops out into the overlay with the shared
// camera, and parks back home at fit when the overlay closes.
func TestBrowserDiagramPopout(t *testing.T) {
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/d.md": {Title: "Flow", Path: "/d.md",
				HTML: "<pre><code class=\"language-mermaid\">graph TD; A-->B; B-->C;</code></pre>"},
		},
	}
	srv := browserServer(t, readingApp(t, svc))
	b := launchBrowser(t)
	b.emulateScheme(t, "light")
	b.navigate(t, srv.URL+"/t/w.io/d/d.md")
	b.waitFor(t, `document.querySelector('pre.mermaid > svg.diagram') && document.querySelector('pre.mermaid > button.diagram-pop')`)

	b.eval(t, `window.keptSVG = document.querySelector('pre.mermaid svg'); window.keptBox = keptSVG.getAttribute('viewBox');
		document.querySelector('button.diagram-pop').click()`)
	b.waitFor(t, `!document.querySelector('#diagram-overlay').hidden && document.querySelector('#diagram-overlay .graph-canvas svg') === keptSVG`)
	if b.eval(t, `document.querySelector('main').inert &&
		document.querySelector('#diagram-overlay .graph-title').textContent === 'Flow' &&
		document.activeElement === document.querySelector('#diagram-overlay .graph-panel')`) != true {
		t.Fatal("opening did not take the room, name the document, and focus the dialog")
	}
	b.key(t, "+")
	b.waitFor(t, `document.querySelector('#diagram-overlay .graph-fit').textContent === '143%'`)
	if b.eval(t, `keptSVG.getAttribute('viewBox') !== keptBox`) != true {
		t.Fatal("zooming did not move the diagram camera")
	}
	b.key(t, "Escape")
	b.waitFor(t, `document.querySelector('#diagram-overlay').hidden`)
	if b.eval(t, `document.querySelector('pre.mermaid > svg') === keptSVG && keptSVG.getAttribute('viewBox') === keptBox &&
		!document.querySelector('main').inert &&
		document.activeElement === document.querySelector('button.diagram-pop')`) != true {
		t.Fatal("closing did not park the diagram home at fit and restore focus")
	}

	// The OS turns dark while the diagram is out: it comes home, re-themes,
	// and the keyboard stays on its popout button.
	b.eval(t, `document.querySelector('button.diagram-pop').click()`)
	b.waitFor(t, `!document.querySelector('#diagram-overlay').hidden`)
	b.emulateScheme(t, "dark")
	b.eval(t, `new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))`) // the change event lands
	b.key(t, "Escape")
	b.waitFor(t, `document.querySelector('pre.mermaid').dataset.theme === 'dark' &&
		document.querySelector('pre.mermaid > svg.diagram') &&
		document.activeElement === document.querySelector('pre.mermaid button.diagram-pop')`)
}

// Mermaid's dark theme fills nodes dark; "neutral" fills them light.
const (
	mermaidFill     = `getComputedStyle(document.querySelector(".pane.focused pre.mermaid svg .node rect")).fill`
	mermaidDarkFill = `(([r, g, b]) => r + g + b < 384)(` + mermaidFill + `.match(/\d+/g).map(Number))`
)

// forcedDarkWorld brands dark.io with a stylesheet that forces dark.
func forcedDarkWorld() map[string]domain.RawDocument {
	return map[string]domain.RawDocument{
		WorldBrandDoc: {Body: "# Branding\n\nDark.\n\n```yaml\nname: Dark\n```\n"},
		WorldBrandCSS: {Body: "# Stylesheet\n\nForced.\n\n```css\n:root { color-scheme: only dark; }\n```\n"},
	}
}

// A boosted swap into a world whose stylesheet forces dark lands before that
// sheet loads (it rides in the body), so the diagram must wait for it (#126).
// The sheet is served late to make that order certain.
func TestBrowserDiagramFollowsWorldScheme(t *testing.T) {
	const diagram = `<pre><code class="language-mermaid">graph TD; A-->B;</code></pre>`
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/a.md": {Title: "A", Path: "/a.md", HTML: diagram + `<p><a href="mark://dark.io/d.md">dark</a></p>`},
			"/d.md": {Title: "D", Path: "/d.md", HTML: diagram},
		},
		raws:      forcedDarkWorld(),
		rawsWorld: "dark.io",
	}
	app, _ := inWorldApp(t, svc)
	app.Pre(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if strings.HasSuffix(c.Request().URL.Path, "/dark.io/site.css") {
				time.Sleep(300 * time.Millisecond)
			}
			return next(c)
		}
	})
	srv := browserServer(t, app)
	b := launchBrowser(t)
	b.emulateScheme(t, "light")

	const fill, darkFill = mermaidFill, mermaidDarkFill
	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	b.waitFor(t, fill)
	if b.eval(t, darkFill) != false {
		t.Fatalf("light room drew a dark diagram: node fill %v", b.eval(t, fill))
	}
	x, y := b.centre(t, `.pane.focused .doc-body a[href^="/t/"]`)
	b.click(t, x, y)
	b.waitFor(t, `location.pathname.endsWith("/d.md") && `+fill)
	if b.eval(t, darkFill) != true {
		t.Errorf("node fill = %v, want mermaid's dark theme", b.eval(t, fill))
	}
}

//go:build browser && unix

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestBrowserFromHere(t *testing.T) {
	svc := graphFixture()
	svc.docs["/a.md"] = domain.Document{Path: "/a.md", Title: "A guide to reading the collection and finding new sources",
		HTML: `<p><a href="c.md">` + strings.Repeat("Long title ", 20) + `</a>
		<a href="b.md">Vision</a> <a href="d.md">Architecture</a></p>
		<h2 id="library-related-pages">Library related pages</h2>`}
	svc.docs["/c.md"] = domain.Document{Path: "/c.md", Title: "C"}
	svc.docs["/d.md"] = domain.Document{Path: "/d.md", Title: "D"}
	neighbors := svc.neighbor["/a.md"]
	neighbors.Out = append(neighbors.Out, domain.Ref{World: "w.io", Path: "/d.md"})
	svc.neighbor["/a.md"] = neighbors
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	resize := func(width int) {
		b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": 800, "deviceScaleFactor": 1, "mobile": false})
	}
	resize(1440)
	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	b.eval(t, `window.stayed = true;
		window.choices = () => [...document.querySelectorAll(".dock-onward .preview-host > a")]
			.filter(a => a.offsetWidth).map(a => a.textContent).join(",")`)
	b.waitFor(t, `choices() === "Vision,Architecture" && document.querySelectorAll(".dock-chip").length === 3`)
	resize(765)
	b.waitFor(t, `!choices() && document.querySelector(".dock-related").offsetWidth &&
		!document.querySelector(".dock-trail").hasAttribute("popover")`)
	resize(1440)
	b.waitFor(t, `choices() === "Vision,Architecture"`)

	const link = `.dock-onward .preview-host:not([hidden]) > a`
	b.eval(t, `document.querySelector("`+link+`").focus()`)
	b.waitFor(t, `document.querySelector(".dock-onward .preview-title a").pathname === "/t/w.io/d/a.md/~/w.io/d/b.md"`)
	x, y := b.centre(t, link)
	b.click(t, x, y)
	b.waitFor(t, `window.stayed && location.pathname === "/t/w.io/d/a.md/~/w.io/d/b.md" &&
		document.querySelectorAll(".dock-entry").length === 2 && !document.querySelector(".dock-onward")`)
}

func TestBrowserReaderFollowsPreview(t *testing.T) {
	svc := graphFixture()
	svc.docs["/a.md"] = domain.Document{Path: "/a.md", Title: "A", HTML: `<p>See <a href="b.md">the next page</a>.</p>`}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	b.navigate(t, srv.URL+"/t/w.io/d/a.md?reader=0")
	b.eval(t, `window.stayed = true;
		window.preview = () => document.querySelector(".reader-panel .doc-body .preview-host");
		preview().querySelector("a").focus()`)
	b.waitFor(t, `preview().querySelector(".preview-title a").href === preview().querySelector("a").href`)
	b.eval(t, `preview().querySelector(".preview-title a").click()`)
	b.waitFor(t, `window.stayed && location.pathname === "/t/w.io/d/a.md/~/w.io/d/b.md" &&
		location.search === "?reader=1" && document.querySelector('.reader-panel h1').textContent === "B" &&
		document.querySelector('[popovertarget="ui:reader-contents"]').hidden`)
}

// There is a copy of the same record behind Reader. A contributor's
// editions should load into the visible one and keep the reader's trail.
func TestBrowserReaderContributors(t *testing.T) {
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/a#b.md":    {Path: "/a#b.md", Title: "Field notes", Version: "3", User: "mira+editing@example.org", Agent: "Notebook"},
			"/a#b.md/v1": {Path: "/a#b.md/v1", Title: "First notes", Version: "1", User: "sam@example.org", Agent: "Notebook"},
		},
		contributions: domain.Contributions{Through: 3, Checked: 3,
			Editions: []domain.EditionCredit{
				{Version: 3, Modified: time.Date(2026, 11, 7, 10, 8, 9, 0, time.UTC), User: "mira+editing@example.org", Agent: "Notebook"},
				{Version: 2, User: "mira+editing@example.org", Agent: "Typesetter"},
				{Version: 1, User: "sam@example.org", Agent: "Notebook"},
			},
		},
	}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/team/d/a%23b.md?reader=0")
	b.eval(t, `window.record = s => document.querySelector(".reader-details " + s);
		document.querySelector('[popovertarget="ui:reader-details"]').click();
		record(".contributors > summary").click()`)
	b.waitFor(t, `record(".credit-group .credit summary bdi").textContent === "mira+editing@example.org" &&
		record(".credit-group:last-of-type .credit summary bdi").textContent === "Notebook" &&
		!document.querySelector(".pane .contributor-list")`)
	b.eval(t, `record(".credit summary").click()`)
	b.waitFor(t, `record(".credit[open] .credit-editions").textContent.includes("Notebook") &&
		record(".credit[open] .credit-editions a").textContent === "v3" &&
		record(".credit[open] .credit-editions:last-child bdi").textContent === "Typesetter" &&
		record(".credit[open] .credit-editions:last-child a").textContent === "v2"`)
	b.eval(t, `record(".credit summary").click();
		record(".credit-group:last-of-type .credit summary").click()`)
	b.waitFor(t, `record(".credit[open] .credit-editions bdi").textContent === "mira+editing@example.org" &&
		record(".credit[open] .credit-editions:last-child bdi").textContent === "sam@example.org"`)
	b.eval(t, `record(".credit-group:last-of-type .credit summary").click();
		record(".credit-group .credit:last-of-type summary").click()`)
	b.waitFor(t, `record(".credit[open] a").href.endsWith("/t/team/d/a%23b.md/~/team/d/a%23b.md/v1?reader=1")`)
	b.eval(t, `record("[data-credit-view=timeline]").click()`)
	b.waitFor(t, `record(".credit-overview").hidden &&
		record(".credit-timeline").offsetHeight > 0 &&
		record(".credit-timeline li:first-child bdi").textContent === "mira+editing@example.org" &&
		record(".credit-timeline li:first-child time").dateTime === "2026-11-07T10:08:09Z"`)
	b.eval(t, `record(".credit-sort").click()`)
	b.waitFor(t, `record(".credit-timeline li:first-child bdi").textContent === "sam@example.org" &&
		record(".credit-timeline li:first-child bdi:last-child").textContent === "Notebook" &&
		record(".credit-timeline li:first-child a").href.endsWith("/t/team/d/a%23b.md/~/team/d/a%23b.md/v1?reader=1")`)
	b.eval(t, `record("[data-credit-view=overview]").click()`)
	b.waitFor(t, `record(".credit-timeline").hidden && record(".credit[open] a").offsetWidth > 0`)
	b.eval(t, `record("[data-credit-view=timeline]").click();
		record(".credit-timeline li:first-child a").click()`)
	b.waitFor(t, `document.querySelector(".reader-panel .doc-body h1").textContent === "First notes" &&
		document.querySelectorAll(".dock-entry").length === 2`)
	b.eval(t, `history.back()`)
	b.waitFor(t, `document.querySelector(".reader-panel .doc-body h1").textContent === "Field notes"`)
}

// At phone width a long trail becomes a menu. Revisiting a page preserves
// later steps, while following a related page starts a new branch.
func TestBrowserCompactTrail(t *testing.T) {
	svc := graphFixture()
	svc.docs["/a.md"] = domain.Document{Path: "/a.md", Title: "Sources and methods", HTML: "<p>Sources</p>"}
	svc.docs["/b.md"] = domain.Document{Path: "/b.md", Title: "A guide to the collection", HTML: "<p>Guide</p>"}
	svc.docs["/c.md"] = domain.Document{Path: "/c.md", Title: "Further reading", HTML: `<p><a href="a.md">Sources</a></p>`}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.call(t, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{{"name": "prefers-reduced-motion", "value": "reduce"}},
	})
	b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 360, "height": 800, "deviceScaleFactor": 1, "mobile": false})
	b.navigate(t, srv.URL+"/t/w.io/d/a.md/~/w.io/d/b.md")
	b.eval(t, "window.stayed = true")
	click := func(selector string) {
		t.Helper()
		x, y := b.centre(t, selector)
		b.click(t, x, y)
	}
	const inView = `(() => { const r = document.querySelector(".pane.focused").getBoundingClientRect();
		return r.left >= 0 && r.right <= innerWidth })()`
	b.waitFor(t, inView+` && document.querySelector(".dock-jump").offsetWidth`)
	click(".nav-menu")
	click("#library-options .graph-open")
	b.waitFor(t, `!document.querySelector("#graph-overlay").hidden && !document.querySelector(":popover-open")`)
	b.key(t, "Escape")
	b.waitFor(t, `document.activeElement.matches(".nav-menu")`)

	click(".dock-jump")
	click(".dock-entry:first-child .dock-link")
	b.waitFor(t, inView+` && location.search === "?focus=0" &&
		document.querySelector(".dock-entry:first-child[aria-current=step]") &&
		document.querySelector(".dock-index").textContent === "1/2"`)
	click(".dock-related")
	b.waitFor(t, `document.querySelector(".dock-chips:popover-open .dock-chip")`)
	click(".dock-chip")
	b.waitFor(t, `location.pathname === "/t/w.io/d/a.md/~/w.io/d/c.md" && window.stayed &&
		document.querySelector(".dock-jump .dock-title").textContent === "Further reading"`)

	click(".dock-head")
	b.waitFor(t, `!document.querySelector(".dock").open`)
	click(".pane.focused .doc-body p a")
	b.waitFor(t, `location.search === "?focus=0" && window.stayed && !document.querySelector(".dock").open`)
	b.navigate(t, srv.URL+"/t/w.io/d/c.md")
	b.waitFor(t, `!document.querySelector(".dock").open`)
	click(".dock-head")
	b.waitFor(t, `document.querySelector(".dock-trail").offsetWidth > 0 && !document.querySelector(".dock-jump").offsetWidth`)
}

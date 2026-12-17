//go:build browser && unix

package web

import "testing"

// The card is an in-place table of contents. Following a result into the
// next pane must leave the reader on the same section and page.
func TestBrowserWorldCardContents(t *testing.T) {
	svc := graphFixture()
	svc.floor = atlasFloor()
	srv := browserServer(t, roomApp(t, NewRoom(svc, "team-a", "/index.md").WithPaneScroll().WithLiveEditions(&fakeWatcher{})))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/u")
	b.eval(t, `window.cardQuery = sel => document.querySelector(".world-card " + sel);
		window.books = () => Array.from(document.querySelectorAll(".world-result:not([hidden]) .preview-host > a"), a => a.textContent).join(",");
		window.filterBooks = term => {
			const input = cardQuery(".world-find input");
			input.focus(); input.value = term; input.dispatchEvent(new Event("input"));
		};
		cardQuery(".world-explore").click()`)
	b.waitFor(t, `books() === "Team Hub,ADR 1,Plan A,Plan B,Notes" && cardQuery(".world-pages span").textContent === "1–5 of 6"`)
	b.eval(t, `cardQuery(".world-next").click()`)
	b.waitFor(t, `books() === "Zeta" && cardQuery(".world-next").disabled`)
	b.eval(t, `cardQuery('[data-section="plans"]').click()`)
	b.waitFor(t, `books() === "Plan A,Plan B" && cardQuery(".world-browse").pathname === "/t/u/~/team-a/d/plans/"`)
	b.eval(t, `filterBooks("missing")`)
	b.waitFor(t, `books() === "" && cardQuery(".world-no-match button").offsetWidth`)
	b.key(t, "Escape")
	b.waitFor(t, `books() === "Plan A,Plan B" && cardQuery(".world-find input").value === ""`)
	b.eval(t, `filterBooks("b.md draft")`)
	b.waitFor(t, `cardQuery('[data-section=""] span:last-child').textContent === "1" &&
			cardQuery('[data-section="adr"]').disabled && !cardQuery('[data-section="plans"]').disabled`)
	b.eval(t, `cardQuery(".world-result:not([hidden]) a").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/team-a/d/plans/b.md" && books() === "Plan B" &&
			cardQuery(".world-find input").value === "b.md draft" && cardQuery('[data-section="plans"]').getAttribute("aria-pressed") === "true"`)
	b.eval(t, `document.querySelector(".nav-activity").click()`)
	b.waitFor(t, `document.querySelector(".canvas > .spine:first-child") && !cardQuery(".world-explore")`)
	b.eval(t, `document.querySelector(".canvas > .spine:first-child").click()`)
	b.waitFor(t, `books() === "Plan B" && cardQuery(".world-find input").value === "b.md draft" &&
		cardQuery('[data-section="plans"]').getAttribute("aria-pressed") === "true"`)
	b.eval(t, `cardQuery(".world-explore").focus()`)
	b.key(t, "Escape")
	b.waitFor(t, `cardQuery(".world-inside").hidden && document.activeElement === cardQuery(".world-explore")`)
	b.eval(t, `cardQuery(".world-explore").click(); cardQuery(".world-browse").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/team-a/d/plans/" && books() === "Plan B"`)
}

// Restored catalogs can arrive well after the new panes are interactive.
func TestBrowserWorldCardLateRestore(t *testing.T) {
	svc := graphFixture()
	svc.floor = atlasFloor()
	srv := browserServer(t, roomApp(t, NewRoom(svc, "team-a", "/index.md").WithPaneScroll()))
	b := launchBrowser(t)
	const loaded = `document.querySelector(".world-result") && !document.querySelector(".world-inside[aria-busy]")`
	for _, tc := range []struct {
		name   string
		scroll bool
		want   float64
	}{
		{"restore after growth", false, 4000},
		{"keep reader scroll", true, 110},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b.navigate(t, srv.URL+"/t/u")
			b.eval(t, `window.floorPane = () => document.querySelector(".worlds").closest(".pane");
				document.head.appendChild(document.createElement("style")).textContent =
					".worlds { padding-bottom: 2000px } .worlds:has(.world-result) { padding-bottom: 6000px }";
				document.querySelector(".world-explore").click()`)
			b.waitFor(t, loaded)
			b.eval(t, `const ajax = htmx.ajax.bind(htmx);
				htmx.ajax = (...args) => new Promise(resolve => { window.finishLoad = () => resolve(ajax(...args)) });
				floorPane().scrollTop = 4000;
				document.querySelector(".world-result a").click()`)
			b.waitFor(t, `window.finishLoad && document.querySelector(".world-inside[aria-busy]") &&
				floorPane().scrollTop > 110 && floorPane().scrollTop < 4000`)
			if tc.scroll {
				b.eval(t, `floorPane().scrollTop = 110`)
			}
			b.eval(t, `finishLoad()`)
			b.waitFor(t, loaded)
			if top := b.eval(t, `floorPane().scrollTop`); top != tc.want {
				t.Fatalf("late catalog moved the pane to %v, want %v", top, tc.want)
			}
		})
	}
}

// A map belongs to the card that opened it, even beside a different
// focused world. The nav shortcut must still open the focused world's map.
func TestBrowserWorldCardMap(t *testing.T) {
	svc := graphFixture()
	svc.floor = testFloor()
	srv := browserServer(t, readingApp(t, svc))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/u")
	b.eval(t, `window.mapShell = () => document.getElementById("map-overlay");
		window.mapReady = name => !mapShell().hidden && !mapShell()._loading && mapShell().querySelector("svg.floor") &&
			document.getElementById("map-title").textContent === name;
		document.querySelector(".world-atlas").click()`)
	b.waitFor(t, `mapReady("team-a") && location.pathname === "/t/u" && document.querySelector('main').inert`)
	if b.eval(t, `(() => {
		const rect = mapShell().querySelector(".graph-panel").getBoundingClientRect();
		return rect.top === 0 && rect.left === 0 && rect.width === document.documentElement.clientWidth &&
			rect.height === document.documentElement.clientHeight;
	})()`) != true {
		t.Fatal("the card map does not fill the viewport")
	}
	b.key(t, "Escape")
	b.waitFor(t, `mapShell().hidden && document.activeElement.matches(".world-atlas")`)
	b.eval(t, `document.querySelector(".world-explore").click()`)
	b.waitFor(t, `document.querySelector(".world-bottom .map-open")`)
	b.eval(t, `document.querySelector(".world-bottom .map-open").click()`)
	b.waitFor(t, `mapReady("team-a")`)
	b.key(t, "Escape")
	b.waitFor(t, `mapShell().hidden && document.activeElement.matches(".world-bottom .map-open") &&
			document.querySelector(".world-explore").getAttribute("aria-expanded") === "true"`)
	b.navigate(t, srv.URL+"/t/u/~/w.io/d/a.md")
	b.eval(t, `document.querySelector(".world-atlas").click()`)
	b.waitFor(t, `document.querySelector("#map-canvas svg") && document.getElementById("map-title").textContent === "team-a"`)
	b.eval(t, `document.querySelector("#map-overlay .map-filter").value = "team-a"`)
	b.key(t, "Escape")
	b.key(t, "m")
	b.waitFor(t, `document.querySelector("#map-canvas svg") && document.getElementById("map-title").textContent === "w.io" &&
			!document.querySelector("#map-overlay .map-filter").value && location.pathname === "/t/u/~/w.io/d/a.md"`)
}

// The record can belong to a different pane from the one driving the
// toolbar. A focused floor doesn't even have a default map URL.
func TestBrowserDocumentMap(t *testing.T) {
	svc := graphFixture()
	svc.floor = testFloor()
	srv := browserServer(t, readingApp(t, svc))
	b := launchBrowser(t)
	for _, focus := range []string{"u", "team-a/d/b.md", "v"} {
		b.navigate(t, srv.URL+"/t/"+focus+"/~/w.io/d/a.md?focus=0&meta=1")
		b.eval(t, `window.mapShell = () => document.getElementById("map-overlay");
			window.mapReady = world => mapShell() && !mapShell().hidden && mapShell().querySelector("svg.floor") &&
				mapShell().dataset.mapUrl === "/w/" + world + "/u?overlay=1" && mapShell().querySelector(".graph-title").textContent === world`)
		if focus == "team-a/d/b.md" {
			b.key(t, "m")
			b.waitFor(t, `mapReady("team-a")`)
			b.eval(t, `mapShell().querySelector(".map-filter").value = "team-a"`)
			b.key(t, "Escape")
			b.waitFor(t, `mapShell().hidden`)
		}
		b.eval(t, `document.querySelector(".meta-backdrop .map-open").click()`)
		b.waitFor(t, `mapReady("w.io") && !mapShell().querySelector(".map-filter").value`)
		b.key(t, "Escape")
		b.waitFor(t, `mapShell().hidden && document.activeElement.matches(".meta-backdrop .map-open")`)
		if focus == "team-a/d/b.md" {
			b.key(t, "m")
			b.waitFor(t, `mapReady("team-a")`)
		}
	}
}

// Two cards can load in the same tick, including when restoring a trail.
// Sharing htmx's default body queue resolves one request before its swap.
func TestBrowserWorldCardsRestoreTogether(t *testing.T) {
	svc := graphFixture()
	svc.floor = connectedFloor()
	srv := browserServer(t, readingApp(t, svc))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/u")
	b.eval(t, `document.querySelectorAll(".world-explore").forEach(button => button.click())`)
	const both = `document.querySelectorAll(".world-result:not([hidden])").length === 7 &&
		!document.querySelector(".world-retry:not([hidden])")`
	b.waitFor(t, both)
	b.eval(t, `document.querySelector('[data-section="plans"]').click();
		document.querySelector(".world-neighbours a").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/studio/d/" &&
		document.querySelector('[data-section="plans"][aria-pressed="true"]') &&
		document.querySelectorAll(".world-result:not([hidden])").length === 4 &&
		!document.querySelector(".world-retry:not([hidden])")`)
}

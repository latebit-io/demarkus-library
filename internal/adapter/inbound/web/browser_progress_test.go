//go:build browser && unix

package web

import (
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// Reading progress is document furniture: a graph pane has nothing to read
// through, so its head carries no "min read".
func TestBrowserProgressOnlyOnDocuments(t *testing.T) {
	srv := browserServer(t, paneScrollApp(t, graphFixture()))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	if b.eval(t, `!!document.querySelector('.pane.focused .pane-progress')`) != true {
		t.Fatal("document pane shows no reading progress")
	}
	b.navigate(t, srv.URL+"/t/w.io/g/a.md")
	if b.eval(t, `!!document.querySelector('.pane-progress')`) != false {
		t.Fatal("graph pane shows reading progress")
	}
}

// Measuring the whole page as a percentage would land on a different
// passage when switching between the pane and Reader.
func TestBrowserReaderKeepsPassage(t *testing.T) {
	text := strings.Repeat("<p>One short paragraph in the reading room.</p>", 10)
	svc := &fakeReading{docs: map[string]domain.Document{
		"/note.md": {Path: "/note.md", Title: "Reading notes", Version: "4",
			HTML: text + `<p id="first">First passage</p>` + text + `<h2 id="second">Second section</h2>` + text},
	}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 390, "height": 650, "deviceScaleFactor": 1, "mobile": false})
	url := srv.URL + "/t/w.io/d/note.md"
	b.navigate(t, url)
	// Leave the paragraph just under the sticky header.
	b.eval(t, `window.blockOffset = (view, id) => view.querySelector(id).getBoundingClientRect().top -
		view.querySelector("header").getBoundingClientRect().bottom;
		window.pane = () => document.querySelector(".pane.focused");
		window.reader = () => document.querySelector(".reader-backdrop");
		pane().scrollTop += blockOffset(pane(), "#first") - 12;`)
	b.key(t, "r")
	b.waitFor(t, `reader() && Math.abs(blockOffset(reader(), "#first") - 12) < 5`)
	if b.eval(t, `reader().querySelector(".doc-margin").getClientRects().length === 0`) != true {
		t.Fatal("Reader opened with the catalog over the article")
	}
	b.eval(t, `reader().scrollTop += blockOffset(reader(), "#second") - 12`)
	b.waitFor(t, `reader().querySelector(".pane-progress").textContent.includes("% · 1 min left") &&
		reader().querySelector(".reader-close").getBoundingClientRect().top >= 0`)
	// centre scrolls even a sticky link, moving the passage before the click.
	b.eval(t, `reader().querySelector(".reader-close").click()`)
	b.waitFor(t, `!reader() && Math.abs(blockOffset(pane(), "#second") - 12) < 5`)

	// A linked section takes precedence over a remembered passage.
	b.navigate(t, url+"?reader=0#first")
	b.waitFor(t, `(() => {
		const view = document.querySelector(".reader-backdrop");
		const offset = view.querySelector("#first").getBoundingClientRect().top -
			view.querySelector(".reader-head").getBoundingClientRect().bottom;
		return offset >= -1 && offset < 40;
	})()`)
}

func TestBrowserReaderContentsAndType(t *testing.T) {
	text := strings.Repeat("<p>A passage long enough to reflow when changing the width or size of the page.</p>", 12)
	const headings = `<h2 id="reader-contents">Reader contents</h2><h2 id="reader-type">Reader type</h2>
		<h2 id="reader-details">Reader details</h2>`
	svc := &fakeReading{docs: map[string]domain.Document{
		"/book.md": {Path: "/book.md", Title: "Book", Version: "4", TitleAnchor: "book",
			HTML: headings + text + `<h2 id="part">One <em>part</em></h2>` + text + `<h3 id="detail">Detail</h3>` + text},
	}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 1440, "height": 850, "deviceScaleFactor": 1, "mobile": false})
	url := srv.URL + "/t/w.io/d/book.md?reader=0"
	b.navigate(t, url)
	b.eval(t, `window.inReader = q => document.querySelector(".reader-backdrop " + q);
		window.article = () => inReader(".doc-body").getBoundingClientRect();
		window.centered = () => Math.abs(article().left + article().right - innerWidth) < 2;
		window.go = name => inReader('[popovertarget="ui:reader-' + name + '"]').click();
		window.initial = article().width;
		window.larger = 1 + parseFloat(getComputedStyle(inReader(".doc-body")).fontSize);
		go("contents")`)
	b.waitFor(t, `centered() && inReader(".reader-contents:popover-open a[href$='#part']").textContent === "One part"`)
	b.eval(t, `inReader(".reader-contents .subsection").click()`)
	b.waitFor(t, `location.hash === "#detail" && inReader(".reader-section").textContent === "Detail" &&
		inReader(".reader-contents [aria-current]").textContent === "Detail" && document.activeElement === inReader("#detail")`)
	b.eval(t, `window.offset = () => inReader("#detail").getBoundingClientRect().top -
		inReader(".reader-head").getBoundingClientRect().bottom;
		window.before = offset(); go("type");
		window.settings = inReader(".reader-type");
		window.menuLeft = settings.getBoundingClientRect().left;
		inReader(".reader-width [value='wide']").click()`)
	if b.eval(t, `(() => {
		const layout = inReader(".reader-layout");
		const width = inReader(".reader-width");
		const scheme = inReader("form.scheme");
		const [one, two] = layout.querySelectorAll("button");
		const columns = group => getComputedStyle(group).gridTemplateColumns.split(" ").length;
		return settings.getBoundingClientRect().left === menuLeft && !settings.previousElementSibling.title &&
			one.offsetWidth === two.offsetWidth && one.getAttribute("aria-pressed") === "true" &&
			columns(layout) === 2 && columns(width) === 3 && columns(scheme) === 3 &&
			scheme.getBoundingClientRect().top - width.getBoundingClientRect().bottom > 12 &&
			[one, two].every(button => button.offsetHeight === width.querySelector("button").offsetHeight &&
				button.scrollWidth <= button.clientWidth && button.querySelector("svg").getBoundingClientRect().width >= 16);
	})()`) != true {
		t.Fatal("Wide should leave both layout choices evenly sized on one line and keep the settings menu in place")
	}
	b.eval(t, `inReader(".reader-size button[value='1']").click();
		inReader(".reader-width button[value='narrow']").click()`)
	b.waitFor(t, `settings.getBoundingClientRect().left === menuLeft && centered() && article().width < initial &&
		before >= 0 && before < 25 &&
		Math.abs(offset() - before) < 2 && getComputedStyle(inReader(".doc-body")).fontSize === larger + "px"`)
	b.key(t, "Escape")
	b.waitFor(t, `settings.previousElementSibling.title === "Reading settings" && !document.querySelector(":popover-open")`)
	b.eval(t, `go("details")`)
	b.waitFor(t, `inReader(".reader-details:popover-open .doc-meta").offsetWidth && Math.abs(offset() - before) < 2`)
	b.key(t, "Escape")
	b.waitFor(t, `!document.querySelector(":popover-open") && inReader(".reader-head")`)
	b.eval(t, `inReader(".reader-close").click()`)
	b.waitFor(t, `!inReader(".reader-head") && !location.hash`)
	b.eval(t, `history.back()`)
	b.waitFor(t, `location.hash === "#detail" && Math.abs(offset() - before) < 2`)
	size := b.eval(t, `String(larger)`)
	b.navigate(t, url)
	b.waitFor(t, `document.querySelector('.reader-panel[data-width="narrow"]')`)
	if got := b.eval(t, `document.querySelector(".reader-type output").value`); got != size {
		t.Fatalf("reopened Reader at text size %v, want %v", got, size)
	}
}

func resizeReader(t *testing.T, b *cdp, width int) {
	t.Helper()
	b.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": 820, "deviceScaleFactor": 1, "mobile": false,
	})
}

const readerLayoutControls = `window.reader = document.querySelector(".reader-backdrop");
	window.findInBook = s => reader.querySelector(s);
	window.sheet = findInBook(".pane-cols");
	window.box = el => el.getBoundingClientRect();
	window.afterPaint = () => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
	window.layout = value => {
		findInBook('[popovertarget="ui:reader-type"]').click();
		findInBook('.reader-layout [value="' + value + '"]').click();
		findInBook('.reader-type').hidePopover();
	};`

// A spread is two consecutive pages of the same article. A section jump
// must also survive the return to continuous scrolling.
func TestBrowserReaderPages(t *testing.T) {
	text := strings.Repeat("<p>One paragraph in a chapter long enough to fill multiple pages.</p>", 36)
	svc := &fakeReading{docs: map[string]domain.Document{
		"/book.md": {Path: "/book.md", Title: "Book", Version: "1",
			HTML: text + `<h2 id="middle">Middle chapter</h2>` + text},
	}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	resizeReader(t, b, 1440)
	url := srv.URL + "/t/w.io/d/book.md?reader=0"
	b.navigate(t, url)
	b.eval(t, readerLayoutControls+`layout("book")`)
	b.waitFor(t, `findInBook(".reader-layout [aria-pressed=true]").value === "book" &&
		findInBook(".reader-pages output").value.startsWith("1–2 of ") &&
		findInBook(".reader-pages button:first-child").disabled`)
	b.key(t, "ArrowRight")
	b.waitFor(t, `findInBook(".reader-pages output").value.startsWith("3–4 of ") &&
		sheet.scrollLeft >= sheet.clientWidth && reader.scrollTop === 0`)
	b.eval(t, `findInBook(".reader-pages button:first-child").click()`)
	b.waitFor(t, `sheet.scrollLeft === 0`)
	b.eval(t, `window.chapter = () => findInBook("#middle").getBoundingClientRect();
		findInBook('[popovertarget="ui:reader-contents"]').click();
		findInBook(".reader-contents a:last-child").click()`)
	b.waitFor(t, `location.hash === "#middle" && sheet.scrollLeft > 0 &&
		chapter().left >= sheet.getBoundingClientRect().left && chapter().right <= sheet.getBoundingClientRect().right`)
	// A narrower window only suspends the two-page preference.
	resizeReader(t, b, 960)
	b.waitFor(t, `findInBook(".reader-layout").hidden && !findInBook(".reader-pages").offsetHeight &&
		chapter().top >= 0 && chapter().bottom < innerHeight`)
	resizeReader(t, b, 1440)
	b.waitFor(t, `!findInBook(".reader-layout").hidden && findInBook(".reader-pages").offsetHeight &&
		chapter().left > 0 && chapter().right <= innerWidth`)
	b.eval(t, `layout("single")`)
	b.waitFor(t, `Math.abs(chapter().top - findInBook(".reader-head").getBoundingClientRect().bottom - 10) < 2`)
	b.eval(t, `layout("book")`)
	b.navigate(t, url)
	b.waitFor(t, `document.querySelector('.reader-panel[data-layout="book"] .reader-pages').offsetHeight > 0`)
}

func TestBrowserReaderLongIndex(t *testing.T) {
	items := strings.Repeat("<li>A long section title that wraps at a narrower width and changes the height of the index</li>", 10)
	items += `<li id="entry"><strong>Design</strong> ` + strings.Repeat("A chapter about the design. ", 30) + "</li>"
	notes := strings.Repeat("<li>Short entry</li>", 32)
	svc := &fakeReading{docs: map[string]domain.Document{
		"/list.md": {Path: "/list.md", Title: "Index", HTML: `<h2 id="index">Sections</h2><ul><li>Notes<ul>` +
			items + `<li id="place">My place</li>` + notes + `</ul></li></ul><h2 id="end">Afterword</h2><p>End.</p>`},
	}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/w.io/d/list.md?reader=0")
	b.eval(t, `window.reader = document.querySelector(".reader-backdrop");
		window.offset = () => reader.querySelector("#place").getBoundingClientRect().top -
			reader.querySelector(".reader-head").getBoundingClientRect().bottom;
		reader.scrollTop += offset() - 10;
		reader.querySelector('[popovertarget="ui:reader-type"]').click();
		reader.querySelector('.reader-width [value="narrow"]').click()`)
	b.waitFor(t, `Math.abs(offset() - 10) < 2`)
	// An inline label must not split the passage inside a long list item.
	b.eval(t, `window.midpoint = () => {
			const item = reader.querySelector("#entry").getBoundingClientRect();
			return item.top + item.height / 2 - reader.querySelector(".reader-head").getBoundingClientRect().bottom;
		};
		reader.scrollTop += midpoint();
		reader.querySelector('.reader-width [value="wide"]').click()`)
	b.waitFor(t, `Math.abs(midpoint()) < 3`)
	b.eval(t, `reader.querySelector('[popovertarget="ui:reader-contents"]').click();
		reader.querySelector('.reader-contents a:last-child').click()`)
	b.waitFor(t, `reader.querySelector(".reader-contents [aria-current]").hash === "#end" &&
		reader.querySelector(".reader-section").textContent === "Afterword"`)
}

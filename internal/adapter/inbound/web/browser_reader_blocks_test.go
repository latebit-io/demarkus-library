//go:build browser && unix

package web

import (
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func openBlockReader(t *testing.T, html string, width int) *cdp {
	t.Helper()
	svc := graphFixture()
	svc.docs["/a.md"] = domain.Document{Path: "/a.md", Title: "Blocks", HTML: html}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	resizeReader(t, b, width)
	b.navigate(t, srv.URL+"/t/w.io/d/a.md?reader=0")
	b.eval(t, readerLayoutControls)
	return b
}

func TestBrowserReaderSinglePageBlocks(t *testing.T) {
	const article = `<p>Text above the directory.</p><pre><code>directory/
    file.md</code></pre>
		<table><thead><tr><th>Limit</th><th>Constant</th><th>Value</th></tr></thead>
		<tbody><tr><td>Request line</td><td>MaxLength</td><td>4096<sup class="sidenote-number"></sup><span class="sidenote">Bytes per line</span></td></tr></tbody></table>
		<pre class="chroma" tabindex="0"><code>`
	longLine := strings.Repeat("long_line", 32)
	html := article + longLine + "</code></pre><pre><code>" + longLine + "</code></pre>"
	b := openBlockReader(t, html, 1664)
	b.eval(t, `window.article = findInBook(".doc-body");
		window.note = article.querySelector("td .sidenote");
		window.aligned = el => Math.abs(box(el).left - box(article).left) < 1 && Math.abs(box(el).right - box(article).right) < 1;
		reader.querySelector('[aria-label="Reading settings"]').click()`)
	for _, width := range []string{"wide", "standard", "narrow"} {
		b.eval(t, `reader.querySelector('.reader-width [value="`+width+`"]').click()`)
		if b.eval(t, `Array.from(article.querySelectorAll("pre, table")).every(aligned) && article.querySelector("pre").tabIndex === -1 &&
			article.querySelector("table").parentElement.tabIndex === -1 && reader.scrollWidth === reader.clientWidth &&
			box(note).width > 0 && box(note).right <= box(note.parentElement).right + 1`) != true {
			t.Errorf("%s Reader blocks extend beyond the selected text column or add a needless tab stop", width)
		}
	}
	b.eval(t, `reader.querySelector(".reader-type").hidePopover()`)
	for _, selector := range []string{"pre.chroma", "pre:last-of-type"} {
		b.eval(t, `window.code = article.querySelector("`+selector+`"); code.focus()`)
		b.key(t, "ArrowRight")
		b.waitFor(t, `document.activeElement === code && code.scrollLeft > 0 && reader.scrollLeft === 0`)
	}
}

// In either layout, the last cell must be reachable without moving
// the article or covering the facing page.
func TestBrowserReaderWideTable(t *testing.T) {
	const columns = 12
	table := "<table><thead><tr>" + strings.Repeat("<th>Column</th>", columns) +
		"</tr></thead><tbody><tr>" + strings.Repeat("<td>Value</td>", columns) + "</tr></tbody></table>"
	svc := &fakeReading{doc: domain.Document{Path: "/book.md", Title: "Book",
		HTML: table + strings.Repeat("<p>A passage on the facing page.</p>", 36)}}
	srv := browserServer(t, paneScrollApp(t, svc))
	b := launchBrowser(t)
	resizeReader(t, b, 1024)
	url := srv.URL + "/t/w.io/d/book.md"
	b.navigate(t, url)
	b.eval(t, `localStorage.setItem("demarkus:reader", JSON.stringify({size:28, width:"narrow"}))`)
	b.navigate(t, url+"?reader=0")
	b.eval(t, readerLayoutControls+`window.grid = sheet.querySelector("table").parentElement;
		window.lastVisible = () => box(grid.querySelector("td:last-child")).right <= box(grid).right + 1;
		grid.focus()`)
	b.key(t, "ArrowRight")
	b.waitFor(t, `document.activeElement === grid && grid.scrollLeft > 0 && reader.scrollWidth === reader.clientWidth &&
		box(grid).width <= box(sheet.querySelector("article")).width + 1`)
	b.eval(t, `grid.scrollLeft = grid.scrollWidth`)
	b.waitFor(t, `lastVisible()`)
	b.eval(t, `grid.scrollLeft = 0; layout("book")`)
	b.waitFor(t, `grid.scrollWidth > grid.clientWidth && box(grid).width <= sheet.querySelector("article").getClientRects()[0].width + 1 &&
		box(grid).right < box(sheet).left + sheet.clientWidth / 2`)
	b.eval(t, `grid.focus(); grid.dispatchEvent(new WheelEvent("wheel", {deltaX: 90, bubbles:true}))`)
	b.key(t, "ArrowRight")
	b.waitFor(t, `document.activeElement === grid && grid.scrollLeft > 0 && sheet.scrollLeft === 0`)
	b.eval(t, `grid.scrollLeft = grid.scrollWidth`)
	b.waitFor(t, `lastVisible()`)
	b.eval(t, `grid.blur()`)
	b.key(t, "ArrowRight")
	b.waitFor(t, `sheet.scrollLeft >= sheet.clientWidth`)
}

// In a spread a tall block scrolls independently. Keep the same row
// or line under the reading edge when switching layouts.
func TestBrowserReaderNestedBlocks(t *testing.T) {
	table := "<table><tbody>" + strings.Repeat("<tr><td>Entry</td></tr>", 70) + "</tbody></table>"
	code := "<pre><code>" + strings.Repeat("line\n", 120) + "</code></pre>"
	html := "<blockquote>" + table + "</blockquote>" +
		`<div class="callout callout-note"><div class="callout-body">` + code + "</div></div>"
	b := openBlockReader(t, html, 1440)
	b.eval(t, `window.row = findInBook("tbody tr:nth-child(32)");
		window.grid = row.closest(".reader-table");
		window.code = findInBook("pre");
		window.offset = el => box(el).top - box(findInBook(".reader-head")).bottom;
		reader.scrollTop += offset(row) - 8;
		layout("book")`)
	b.waitFor(t, `grid.tabIndex === 0 && grid.scrollTop > 0 && Math.abs(box(row).top - box(grid).top - 8) < 3`)
	b.eval(t, `row = findInBook("tbody tr:nth-child(44)"); grid.scrollTop = row.offsetTop - 8; afterPaint()`)
	b.eval(t, `layout("single")`)
	b.waitFor(t, `grid.tabIndex === -1 && Math.abs(offset(row) - 8) < 3`)
	b.eval(t, `reader.scrollTop += offset(code) + box(code).height / 2; layout("book")`)
	b.waitFor(t, `code.tabIndex === 0 && Math.abs(code.scrollTop - code.scrollHeight / 2) < 3 &&
		box(code).left >= 0 && box(code).right <= innerWidth`)
	b.eval(t, `code.scrollTop = code.scrollHeight / 3; afterPaint()`)
	b.eval(t, `layout("single")`)
	b.waitFor(t, `code.tabIndex === -1 && Math.abs(offset(code) + box(code).height / 3) < 3`)
}

// Only the first part wraps in the trail. An overall height fraction
// lands hundreds of pixels away from the same text in the second part.
func TestBrowserReaderWrappedSourceLine(t *testing.T) {
	long := strings.Repeat("directory/", 20) + "file.md\n"
	code := strings.Repeat(long, 30) + strings.Repeat("short\n", 18) + "target\n" + strings.Repeat("short\n", 100)
	b := openBlockReader(t, "<pre><code>"+code+"</code></pre>", 1440)
	b.eval(t, `window.lineOffset = view => {
			const text = view.querySelector("pre code").firstChild;
			const pos = text.data.indexOf("target");
			const range = new Range();
			range.setStart(text, pos);
			range.setEnd(text, pos + 1);
			return box(range).top - box(view.querySelector("header")).bottom;
		};
		window.pane = () => document.querySelector(".pane.focused");
		reader.scrollTop += lineOffset(reader) - 6;
		findInBook(".reader-close").click()`)
	b.waitFor(t, `!document.querySelector(".reader-backdrop") && Math.abs(lineOffset(pane()) - 6) < 2`)
	b.eval(t, `pane().scrollTop += lineOffset(pane()) - 9; pane().querySelector(".reader-link").click()`)
	b.waitFor(t, `Math.abs(lineOffset(document.querySelector(".reader-backdrop")) - 9) < 2`)
}

func TestBrowserReaderRevisitedBlocks(t *testing.T) {
	paragraph := "<p>Paragraph with enough content to test the reading position on either page.</p>"
	for _, tt := range []struct{ name, html string }{
		{"code", "<pre><code>" + strings.Repeat("entry\n", 160) + "</code></pre>"},
		{"table", "<table><tbody>" + strings.Repeat("<tr><td>Entry</td></tr>", 110) + "</tbody></table>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := openBlockReader(t, strings.Repeat(paragraph, 8)+tt.html+strings.Repeat(paragraph, 30), 1440)
			b.eval(t, `layout("book");
				window.block = findInBook("pre, .reader-table");
				window.turn = n => findInBook('.reader-pages [value="' + n + '"]').click();
				turn(1)`)
			b.waitFor(t, `box(block).left >= 0 && box(block).left < innerWidth / 2 && block.tabIndex === 0`)
			b.eval(t, `block.scrollTop = 1476; afterPaint()`)
			b.eval(t, `turn(1); turn(-1)`)
			b.waitFor(t, `block.scrollTop === 1476`)
			resizeReader(t, b, 1442)
			b.eval(t, `afterPaint()`)
			b.waitFor(t, `Math.abs(block.scrollTop - 1476) < 2`)
		})
	}
}

func TestBrowserReaderTablePreview(t *testing.T) {
	html := `<table><tbody><tr><td><a href="b.md">Guide</a></td>` +
		strings.Repeat("<td>UnbreakableColumn</td>", 10) + "</tr></tbody></table>"
	b := openBlockReader(t, html, 1440)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	// Reproduce WebKit's filtered scroll container in the Chrome suite.
	b.eval(t, `layout("book");
		window.grid = findInBook(".reader-table");
		grid.style.filter = "opacity(.9999)";
		window.sourceLink = grid.querySelector(".preview-host > a");
		window.preview = grid.querySelector(".preview-card");
		sourceLink.focus()`)
	b.waitFor(t, `grid.scrollWidth > grid.clientWidth && preview.querySelector(".preview-title a").href === sourceLink.href`)
	b.eval(t, `grid.scrollLeft = grid.scrollWidth`)
	b.waitFor(t, `grid.scrollLeft > 0 && !preview.offsetWidth`)
	b.eval(t, `grid.scrollLeft = 0`)
	b.waitFor(t, `preview.offsetWidth > 0`)
	b.eval(t, `sourceLink.blur()`)
	b.waitFor(t, `!preview.offsetWidth`)
	x, y := b.centre(t, ".reader-panel .reader-table .preview-host > a")
	b.call(t, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
	b.waitFor(t, `preview.offsetWidth && preview.querySelector(".preview-title a").href === sourceLink.href`)
	x, y = b.centre(t, ".reader-panel .reader-table .preview-title a")
	b.click(t, x, y)
	b.waitFor(t, `location.pathname === "/t/w.io/d/a.md/~/w.io/d/b.md" && location.search === "?reader=1"`)
}

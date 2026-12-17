//go:build browser && unix

package web

import (
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// A starter submits on its own. The consulted list includes a third book,
// but only the two actually cited should join the trail, in prose order.
func TestBrowserLibrarianCitations(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "Archive", Path: "/a.md", HTML: "<p>Archive</p>"},
		"/b.md": {Title: "Books", Path: "/b.md", HTML: "<p>Books</p>"},
		"/c.md": {Title: "Catalog", Path: "/c.md", HTML: "<p>Catalog</p>"},
	}}
	lib := &fakeLibrarian{events: []domain.LibrarianEvent{
		{Kind: domain.LibrarianTrace, Text: "searched the catalog"},
		{Kind: domain.LibrarianSourceOpened, Text: "Archive", Ref: domain.Ref{World: "w.io", Path: "/a.md"}},
		{Kind: domain.LibrarianSourceOpened, Text: "Books", Ref: domain.Ref{World: "w.io", Path: "/b.md"}},
		{Kind: domain.LibrarianSourceOpened, Text: "Catalog", Ref: domain.Ref{World: "w.io", Path: "/c.md"}},
		{Kind: domain.LibrarianAnswer, Text: `Read <a href="mark://w.io/b.md">Books</a>, then <a href="mark://w.io/a.md">Archive</a>.`},
		{Kind: domain.LibrarianDone},
	}}
	srv := browserServer(t, roomApp(t, NewRoom(svc, "w.io", "/index.md").WithPaneScroll().WithLibrarian(lib)))
	b := launchBrowser(t)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	b.navigate(t, srv.URL+"/t/a")
	b.eval(t, `window.ask = sel => document.querySelector(sel);
		ask(".ask-starters button").click()`)
	b.waitFor(t, `ask(".ask-open") && !ask(".ask-live") && !ask(".ask-send").disabled &&
		ask(".ask-q").textContent === "What is in this universe?" &&
		ask(".ask-input").placeholder === "Ask a follow-up…" && document.activeElement === ask(".ask-input")`)
	b.eval(t, `ask(".ask-reuse").click()`)
	b.waitFor(t, `ask(".ask-input").value === ask(".ask-q").textContent`)
	b.eval(t, `ask(".ask-input").value = "What changed?";
		ask(".ask-source .preview-host > a").focus()`)
	b.waitFor(t, `document.querySelectorAll(".ask-source").length === 3 &&
		ask(".ask-source .preview-title a")?.pathname === "/t/a/~/w.io/d/a.md"`)
	b.eval(t, `ask(".ask-open").click()`)
	b.waitFor(t, `location.pathname === "/t/a/~/w.io/d/b.md/~/w.io/d/a.md" &&
		ask(".ask-context a")?.textContent === "Books" && ask(".ask-input").value === "What changed?"`)
	b.eval(t, `ask(".ask-input").focus()`)
	b.key(t, "Enter")
	b.waitFor(t, `ask(".ask-q")?.textContent === "What changed?" && !ask(".ask-live") &&
		ask(".ask-input").value === ""`)
}

// Even swap:none fires after:swap. A successful POST only consumes the
// text it sent, since the next question may already be under way.
func TestBrowserLibrarianDraftDuringPost(t *testing.T) {
	lib := &fakeLibrarian{events: []domain.LibrarianEvent{{Kind: domain.LibrarianAnswer, Text: "An answer."}}}
	srv := browserServer(t, roomApp(t, NewRoom(graphFixture(), "w.io", "/index.md").WithPaneScroll().WithLibrarian(lib)))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/a")
	b.eval(t, `window.ask = sel => document.querySelector(sel);
		window.box = ask(".ask-input");
		box.form.addEventListener("htmx:after:swap", e => { window.statusCode = e.detail.ctx.response.status });
		box.value = "界".repeat(1600);
		ask(".ask-send").click()`)
	b.waitFor(t, `window.statusCode === 400`)
	if b.eval(t, `box.value === "界".repeat(1600) && !ask(".exchange") && !ask(".ask-send").disabled`) != true {
		t.Fatal("a rejected question should remain editable")
	}
	b.eval(t, `box.value = "First question?";
		ask(".ask-send").click();
		box.value = "Next question?";
		box.dispatchEvent(new Event("input", {bubbles:true}))`)
	b.waitFor(t, `window.statusCode === 200 && ask(".ask-q")?.textContent === "First question?" && !ask(".ask-live")`)
	if b.eval(t, `box.value`) != "Next question?" {
		t.Fatal("the first POST erased the follow-up draft")
	}
}

// Opening a source already on the trail can leave the conversation
// collapsed for several swaps, with no textarea to carry the draft.
func TestBrowserLibrarianCollapsedDraft(t *testing.T) {
	svc := graphFixture()
	svc.floor = testFloor()
	lib := &fakeLibrarian{history: []domain.LibrarianExchange{{
		Question: "What is here?", Answer: "See A.",
		Sources: []domain.LibrarianSource{{World: "w.io", Path: "/a.md", Title: "A"}},
	}}}
	room := NewRoom(svc, "w.io", "/index.md").WithPaneScroll().WithLibrarian(lib).WithLiveEditions(&fakeWatcher{})
	srv := browserServer(t, roomApp(t, room))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/u/~/w.io/d/a.md/~/a")
	b.eval(t, `window.ask = sel => document.querySelector(sel);
		ask(".ask-input").value = "Follow up?";
		ask(".ask-source .preview-host > a").click()`)
	b.waitFor(t, `ask(".canvas > .spine:last-child") && !ask(".ask-input")`)
	b.eval(t, `ask(".canvas > .pane:first-child .pane-address").click()`)
	b.waitFor(t, `ask(".canvas > .focused:first-child") && !ask(".ask-input")`)
	b.eval(t, `ask(".canvas > .spine:last-child").click()`)
	b.waitFor(t, `ask(".ask-input")?.value === "Follow up?"`)
	b.eval(t, `ask(".ask-source .preview-host > a").click()`)
	b.waitFor(t, `!ask(".ask-input")`)
	b.eval(t, `ask(".nav-activity").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/w.io/d/a.md/~/v"`)
	b.eval(t, `ask(".nav-librarian").click()`)
	b.waitFor(t, `ask(".ask-input")?.value === ""`)
	b.eval(t, `window.previousBox = ask(".ask-input"); previousBox.value = "Discard me";
		ask(".ask-reset button").click()`)
	b.waitFor(t, `!previousBox.isConnected && ask(".ask-input")?.value === ""`)
}

// The long answer starts with the sources in view. The return trip and
// expanding a trace must not lose the question above the scroll window.
func TestBrowserLibrarianLongAnswer(t *testing.T) {
	lib := &fakeLibrarian{history: []domain.LibrarianExchange{{
		Question: "What is here?", Answer: strings.Repeat("An answer. ", 350),
		Steps:   []domain.LibrarianStep{{Text: "looked up the subject"}, {Text: "opened the book"}},
		Sources: []domain.LibrarianSource{{World: "w.io", Path: "/a.md", Title: "A"}},
	}}}
	srv := browserServer(t, roomApp(t, librarianRoom(lib).WithPaneScroll()))
	b := launchBrowser(t)
	b.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	b.navigate(t, srv.URL+"/t/a")
	b.eval(t, `window.ask = sel => document.querySelector(sel);
		window.topOf = sel => ask(sel).getBoundingClientRect().top`)
	b.waitFor(t, `ask(".ask-jump").textContent.includes("Question")`)
	b.eval(t, `ask(".ask-jump").click()`)
	b.waitFor(t, `ask(".ask-jump").textContent.includes("Sources") && topOf(".ask-q") >= topOf("#librarian-transcript")`)
	b.eval(t, `window.summaryY = topOf(".ask-steps summary"); ask(".ask-steps summary").click()`)
	b.waitFor(t, `ask(".ask-steps").open && Math.abs(topOf(".ask-steps summary")-summaryY) < 2`)
	b.eval(t, `ask(".ask-jump").click()`)
	b.waitFor(t, `topOf(".ask-list") < topOf(".ask-row") && ask(".ask-jump").textContent.includes("Question")`)
}

// Only completed calls should carry source links and citations, even
// when another section of the same document was already opened.
func TestBrowserLibrarianReadingPath(t *testing.T) {
	a := domain.Ref{World: "w.io", Path: "/a.md"}
	b := domain.Ref{World: "w.io", Path: "/b.md"}
	missing := domain.Ref{World: "w.io", Path: "/missing.md"}
	parallel := &domain.LibrarianVisit{Tool: "open", Round: 2, From: 1}
	lib := &fakeLibrarian{release: make(chan struct{}), events: []domain.LibrarianEvent{
		{Kind: domain.LibrarianTrace, Text: "searched", Visit: &domain.LibrarianVisit{Tool: "lookup", Round: 1, Subject: "A & B"}},
		{Kind: domain.LibrarianTrace, Text: "opened", Ref: a, Visit: parallel},
		{Kind: domain.LibrarianTrace, Text: "opened", Ref: b, Visit: parallel},
		{Kind: domain.LibrarianSourceOpened, Text: "Books", Ref: b, ReadStep: 3},
		{Kind: domain.LibrarianSourceOpened, Text: "Archive <em>", Ref: a, ReadStep: 2},
		{Kind: domain.LibrarianTrace, Text: "opened", Ref: missing, Visit: &domain.LibrarianVisit{Tool: "open", Round: 3}},
		{Kind: domain.LibrarianTrace, Text: "missing", Visit: &domain.LibrarianVisit{FailedStep: 4}},
		{Kind: domain.LibrarianTrace, Text: "opened §more", Ref: a, Visit: &domain.LibrarianVisit{Tool: "open", Round: 4, Subject: "#more"}},
		{Kind: domain.LibrarianTrace, Text: "opened §index", Ref: a, Visit: &domain.LibrarianVisit{Tool: "open", Round: 4, Subject: "#index"}},
		{Kind: domain.LibrarianSourceOpened, Text: "Archive <em>", Ref: a, ReadStep: 7},
		{Kind: domain.LibrarianAnswer, Text: `See <a href="mark://w.io/a.md">Archive</a>.`},
	}}
	svc := &fakeReading{doc: domain.Document{Title: "Doc", Path: "/doc.md", HTML: `<h2 id="reading-path">Reading path</h2>`}}
	srv := browserServer(t, roomApp(t, NewRoom(svc, "w.io", "/index.md").WithPaneScroll().WithLibrarian(lib)))
	page := launchBrowser(t)
	page.call(t, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})
	page.navigate(t, srv.URL+"/t/w.io/d/doc.md/~/a")
	page.eval(t, `window.ask = sel => document.querySelector(sel);
		window.pathNode = n => ask('.reading-path [data-node="'+n+'"]');
		ask(".ask-starters button").click()`)
	page.waitFor(t, `ask(".ask-live") && ask(".ask-path-view .visit.failed")`)
	page.eval(t, `ask(".ask-path-open").click()`)
	page.waitFor(t, `pathNode(7)?.matches(".read") && ask("main").inert && ask(".reading-path .graph-fit").textContent==="100%"`)
	if page.eval(t, `pathNode(2).getAttribute("transform").split(" ")[0] === pathNode(3).getAttribute("transform").split(" ")[0] &&
		pathNode(2).matches(".read") && pathNode(3).matches(".read") && !pathNode(6).matches(".read") &&
		ask('.reading-path .path-result[data-from="1"][data-to="2"]') &&
		ask('.reading-path .path-result[data-from="1"][data-to="3"]') &&
		pathNode(2).querySelector("title").textContent.includes("Archive <em>") &&
		ask(".reading-path .path-marker").textContent === "Latest round" &&
		!ask(".reading-path a, .reading-path .cited") && pathNode(4).classList.contains("failed")`) != true {
		t.Fatal("live path did not preserve the search and both branches")
	}
	page.key(t, "+")
	page.waitFor(t, `ask(".reading-path .graph-fit").textContent==="143%"`)
	close(lib.release)
	page.waitFor(t, `!ask(".ask-live") && pathNode(2)?.matches("a.cited") && pathNode(3)?.matches("a:not(.cited)") &&
		!pathNode(6).matches("a, .read, .cited") && pathNode(7).matches("a.cited") && document.querySelectorAll(".ask-source").length === 2 &&
		ask(".reading-path .path-marker").textContent === "Cited document" &&
		ask(".reading-path .graph-fit").textContent==="143%" && !ask(".ask-path-view svg")`)
	page.eval(t, `pathNode(2).focus()`)
	page.waitFor(t, `pathNode(0).classList.contains("node-hot") && !pathNode(3).classList.contains("node-hot")`)
	page.key(t, "Escape")
	page.waitFor(t, `ask(".reading-path").hidden && document.activeElement===ask(".ask-path-open") && !ask("main").inert`)
	page.eval(t, `ask(".ask-path-open").click()`)
	page.waitFor(t, `pathNode(2)?.getAttribute("href")==="/t/w.io/d/doc.md/~/a/~/w.io/d/a.md" && !pathNode(4).hasAttribute("href")`)
}

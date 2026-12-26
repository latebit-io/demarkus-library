package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// authedApp wires the reading routes behind a middleware that marks every
// request as past the turnstile — the cataloging desk's affordances and write
// routes are auth-gated, so handler tests need an authenticated identity.
func authedApp(t *testing.T, svc *fakeReading) *echo.Echo {
	t.Helper()
	return roomApp(t, NewRoom(svc, "soul.demarkus.io", "/index.md"), markAuthed)
}

func markAuthed(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Set(authedKey, true)
		return next(c)
	}
}

func postForm(app *echo.Echo, target string, form url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	app.ServeHTTP(rec, req)
	return rec
}

func TestEditFormPrefills(t *testing.T) {
	svc := &fakeReading{draft: domain.EditDraft{
		Path: "/adr/0007.md", Body: "# ADR 7\n\nbody", Title: "ADR 7",
		Tags: []string{"adr", "decision"}, Importance: "0.9", Status: "accepted", Version: 7,
	}}
	rec := get(authedApp(t, svc), "/w/soul.demarkus.io/edit/adr/0007.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`action="/w/soul.demarkus.io/edit/adr/0007.md"`,
		`data-copy="mark://soul.demarkus.io/adr/0007.md"`, // copy affordance (#94)
		`name="version" value="7"`,
		`aria-label="Document markdown"`,
		`name="title" value="ADR 7"`,
		`value="adr, decision"`,     // tags input
		`# ADR 7`,                   // body in the textarea
		`value="accepted" selected`, // status picker reflects current
		`hx-post="/w/soul.demarkus.io/preview"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit form missing %q", want)
		}
	}
	if svc.called != "EditDraft" {
		t.Errorf("called %q, want EditDraft", svc.called)
	}
}

func TestSaveEditPublishesAndRedirects(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/x.md"}}
	form := url.Values{
		"version":    {"3"},
		"title":      {"X"},
		"tags":       {"adr, decision"},
		"status":     {"accepted"},
		"importance": {"0.8"},
		"body":       {"# X\n\nnew body"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/w/root/d/x.md" {
		t.Errorf("redirect = %q, want /w/root/d/x.md", loc)
	}
	if svc.gotBody != "# X\n\nnew body" || svc.gotVersion != 3 {
		t.Errorf("captured body/version = %q / %d", svc.gotBody, svc.gotVersion)
	}
	// Status folds into tags as the status: axis; metadata never in the body.
	if got := strings.Join(svc.gotMeta.Tags, ","); got != "adr,decision,status:accepted" {
		t.Errorf("tags = %q, want adr,decision,status:accepted", got)
	}
	if svc.gotMeta.Title != "X" || svc.gotMeta.Importance != "0.8" {
		t.Errorf("meta = %+v", svc.gotMeta)
	}
}

func TestSaveEditConflictReRendersWithBanner(t *testing.T) {
	svc := &fakeReading{publishErr: domain.ErrConflict}
	form := url.Values{"version": {"2"}, "body": {"# mine\n\nkeep this"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "changed since you opened it") {
		t.Errorf("conflict banner missing")
	}
	if !strings.Contains(body, "keep this") {
		t.Errorf("submitted body must be preserved on conflict")
	}
}

func TestSaveEditMergeCandidateReRenders(t *testing.T) {
	// A stale edit returns a merge candidate, not an error: the editor re-opens
	// with the merged body, the version to resolve at, and a notice — the work
	// is advanced and preserved, not lost to a bare reload.
	svc := &fakeReading{publishCand: &domain.MergeCandidate{
		Body:             "intro\n<<<<<<< yours\nmine\n=======\ntheirs\n>>>>>>> current\n",
		PublishAtVersion: 9,
		HasMarkers:       true,
	}, mergeFields: domain.MetaFields{Title: "Their title", Tags: []string{"a", "c"}, Importance: "0.8", Status: "wip"}}
	form := url.Values{"version": {"7"}, "body": {"mine"}, "title": {"Old title"}, "tags": {"a"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"some lines conflict",      // the merge notice (HasMarkers branch)
		`name="version" value="9"`, // re-publish at the broker's resolve version
		"theirs",                   // the merged body, dropped into the textarea
		`value="Their title"`, `value="a, c"`, `value="0.8"`, `value="wip" selected`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("merge re-render missing %q", want)
		}
	}
	// The conflict banner (error) must NOT show — a merge is not an error.
	if strings.Contains(body, "changed since you opened it") {
		t.Errorf("merge candidate should not render the conflict error banner")
	}
}

func TestSaveEditWithoutMergedFieldsKeepsTheSubmittedForm(t *testing.T) {
	svc := &fakeReading{publishCand: &domain.MergeCandidate{Body: "merged", PublishAtVersion: 9}, mergeErr: errors.New("world unreachable")}
	form := url.Values{"version": {"7"}, "body": {"my words"}, "title": {"My title"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	body := rec.Body.String()
	for _, want := range []string{`name="version" value="7"`, "my words", `value="My title"`, "Save failed"} {
		if !strings.Contains(body, want) {
			t.Errorf("re-render (status %d) missing %q", rec.Code, want)
		}
	}
}

func TestSaveEditRejectsMalformedVersion(t *testing.T) {
	svc := &fakeReading{}
	form := url.Values{"version": {"not-a-number"}, "body": {"# x"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if svc.called == "Publish" {
		t.Errorf("must not publish with an unparseable version")
	}
}

func TestSaveEditNotFoundMaps404(t *testing.T) {
	svc := &fakeReading{publishErr: domain.ErrNotFound}
	form := url.Values{"version": {"2"}, "body": {"# gone"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (ErrNotFound)", rec.Code)
	}
}

func TestSaveEditUnknownErrorMaps502(t *testing.T) {
	svc := &fakeReading{publishErr: errors.New("broker exploded")}
	form := url.Values{"version": {"2"}, "body": {"# keep me"}}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502 (unmapped error)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "keep me") {
		t.Errorf("submitted body must be preserved on an unexpected error")
	}
}

func TestNewFormCreateMode(t *testing.T) {
	rec := get(authedApp(t, &fakeReading{}), "/w/root/new?dir=/plans/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`action="/w/root/new"`,        // create posts to /new, no path in the action
		`name="path" value="/plans/"`, // path field pre-filled from ?dir
		`>Create</button>`,            // create-mode button label
	} {
		if !strings.Contains(body, want) {
			t.Errorf("new form missing %q", want)
		}
	}
	// Create mode carries no version field (version 0 is implicit).
	if strings.Contains(body, `name="version"`) {
		t.Errorf("create form must not render a version field")
	}
}

func TestCreateDocPublishesAtVersionZero(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/plans/new.md"}}
	form := url.Values{
		"path":   {"/plans/new.md"},
		"title":  {"New Plan"},
		"tags":   {"plans"},
		"status": {"draft"},
		"body":   {"# New Plan"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/new", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/w/root/d/plans/new.md" {
		t.Errorf("redirect = %q", loc)
	}
	if svc.gotVersion != 0 {
		t.Errorf("expected_version = %d, want 0 (create sentinel)", svc.gotVersion)
	}
	if got := strings.Join(svc.gotMeta.Tags, ","); got != "plans,status:draft" {
		t.Errorf("tags = %q", got)
	}
}

func TestCreateDocRejectsDirectoryPath(t *testing.T) {
	svc := &fakeReading{}
	rec := postForm(authedApp(t, svc), "/w/root/new", url.Values{"path": {"/plans/"}, "body": {"x"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if svc.called == "Publish" {
		t.Errorf("a directory path must not publish")
	}
	if !strings.Contains(rec.Body.String(), "not a directory") {
		t.Errorf("expected a path-guidance banner")
	}
}

func TestCreateDocPathExistsConflict(t *testing.T) {
	svc := &fakeReading{publishErr: domain.ErrConflict}
	rec := postForm(authedApp(t, svc), "/w/root/new", url.Values{"path": {"/plans/x.md"}, "body": {"x"}})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "already exists") {
		t.Errorf("create conflict must say the path is taken, got: %s", rec.Body.String())
	}
}

func TestWriteErrorsTellTheReaderWhy(t *testing.T) {
	refused := &domain.RefusedError{Reason: "secret found: aws-key at line 3"}
	for _, tc := range []struct {
		target string
		err    error
		status int
		says   string
	}{
		{"/w/root/new", refused, http.StatusUnprocessableEntity, "refused this: secret found: aws-key at line 3."},
		{"/w/root/append/x.md", refused, http.StatusUnprocessableEntity, "refused this: secret found: aws-key at line 3."},
		{"/w/root/edit/x.md", domain.ErrOutcomeUnknown, http.StatusBadGateway, "may already be saved"},
		{"/w/root/append/x.md", domain.ErrOutcomeUnknown, http.StatusBadGateway, "may already be saved"},
	} {
		svc := &fakeReading{publishErr: fmt.Errorf("broker: write: %w", tc.err)}
		form := url.Values{"path": {"/x.md"}, "version": {"2"}, "body": {"# keep me"}}
		rec := postForm(authedApp(t, svc), tc.target, form)
		page := html.UnescapeString(rec.Body.String())
		if rec.Code != tc.status || !strings.Contains(page, tc.says) || !strings.Contains(page, "# keep me") {
			t.Errorf("%s with %v: status %d, want %d saying %q with the text kept", tc.target, tc.err, rec.Code, tc.status, tc.says)
		}
		if strings.Contains(page, "try again") {
			t.Errorf("%s with %v invites a blind retry", tc.target, tc.err)
		}
	}
}

func TestSavedTextKeepsTheNewlinesTyped(t *testing.T) {
	for _, target := range []string{"/w/root/new", "/w/root/edit/x.md", "/w/root/append/x.md"} {
		svc := &fakeReading{doc: domain.Document{Path: "/x.md"}}
		form := url.Values{"path": {"/x.md"}, "version": {"2"}, "body": {"# T\r\n\r\ntext\r\n"}}
		rec := postForm(authedApp(t, svc), target, form)
		if rec.Code != http.StatusSeeOther || svc.gotBody != "# T\n\ntext\n" {
			t.Errorf("%s: status %d stored %q", target, rec.Code, svc.gotBody)
		}
	}
}

func TestNewAffordanceGatedAndFolderScoped(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "D", Path: "/plans/x.md"}}
	// Unauthenticated: no new link.
	if body := get(readingApp(t, svc), "/t/root/d/plans/x.md").Body.String(); strings.Contains(body, "/new?dir=") {
		t.Errorf("new affordance must be hidden without a session")
	}
	// Authenticated: new link pre-fills the current folder.
	body := get(authedApp(t, svc), "/t/root/d/plans/x.md").Body.String()
	if !strings.Contains(body, "/w/root/new?dir=%2Fplans%2F") {
		t.Errorf("new affordance missing or wrong folder: %s", body)
	}
}

func TestAppendFormBodyOnly(t *testing.T) {
	rec := get(authedApp(t, &fakeReading{}), "/w/root/append/log.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `action="/w/root/append/log.md"`) {
		t.Errorf("append form action wrong")
	}
	// Append carries no metadata fields and no version (match input markup, not
	// the CSS selectors in <head> that mention name="title"/name="tags").
	for _, absent := range []string{`name="title" value=`, `name="tags" value=`, `name="path"`, `name="version"`} {
		if strings.Contains(body, absent) {
			t.Errorf("append form must not render %q", absent)
		}
	}
	if !strings.Contains(body, "edit-append-note") {
		t.Errorf("append form should explain it only adds content")
	}
}

func TestAppendDocAddsAndRedirects(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/log.md"}}
	rec := postForm(authedApp(t, svc), "/w/root/append/log.md", url.Values{"body": {"\n- new entry"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if rec.Header().Get("Location") != "/w/root/d/log.md" {
		t.Errorf("redirect = %q", rec.Header().Get("Location"))
	}
	if svc.called != "Append" || svc.gotBody != "\n- new entry" {
		t.Errorf("append not invoked with body: called=%q body=%q", svc.called, svc.gotBody)
	}
}

func TestAppendDocRejectsEmpty(t *testing.T) {
	svc := &fakeReading{}
	rec := postForm(authedApp(t, svc), "/w/root/append/log.md", url.Values{"body": {"   \n  "}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if svc.called == "Append" {
		t.Errorf("empty append must not write")
	}
	if !strings.Contains(rec.Body.String(), "Nothing to append") {
		t.Errorf("expected empty-append guidance")
	}
}

func TestAppendAffordanceGatedOnAuth(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "D", Path: "/log.md"}}
	if body := get(readingApp(t, svc), "/t/root/d/log.md").Body.String(); strings.Contains(body, "/append/") {
		t.Errorf("append affordance must be hidden without a session")
	}
	if body := get(authedApp(t, svc), "/t/root/d/log.md").Body.String(); !strings.Contains(body, "/w/root/append/log.md") {
		t.Errorf("append affordance missing for an authed reader")
	}
}

func TestEditPreviewRendersFragment(t *testing.T) {
	svc := &fakeReading{}
	rec := postForm(authedApp(t, svc), "/w/root/preview", url.Values{"body": {"hello"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<p>hello</p>") {
		t.Errorf("preview fragment = %q", rec.Body.String())
	}
}

func TestEditPreviewRestoresLiftedTitle(t *testing.T) {
	// The renderer lifts a leading H1 into Title (shown in the reader's pane
	// head); the preview has no head, so the fragment must put it back —
	// escaped, since Title is plain text.
	svc := &fakeReading{}
	rec := postForm(authedApp(t, svc), "/w/root/preview",
		url.Values{"body": {"# Tags & <Things>\n\nhello"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<h1>Tags &amp; &lt;Things&gt;</h1>") {
		t.Errorf("lifted title missing from preview: %q", body)
	}
	if !strings.Contains(body, "<p>hello</p>") {
		t.Errorf("preview body missing: %q", body)
	}
}

func TestEditAffordanceGatedOnAuth(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "D", Path: "/adr/0007.md"}}
	// Unauthenticated: no edit link.
	if body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/adr/0007.md").Body.String(); strings.Contains(body, "/edit/") {
		t.Errorf("edit affordance must be hidden without a session")
	}
	// Authenticated: edit link present.
	if body := get(authedApp(t, svc), "/t/soul.demarkus.io/d/adr/0007.md").Body.String(); !strings.Contains(body, `/w/soul.demarkus.io/edit/adr/0007.md`) {
		t.Errorf("edit affordance missing for an authed reader")
	}
}

func TestEditAffordancesCarryTrailContext(t *testing.T) {
	// Edit/new/append minted from a trail pane carry the trail + pane index as
	// return context, so the desk can land the reader back on the canvas.
	svc := &fakeReading{doc: domain.Document{Title: "D", Path: "/plans/x.md"}}
	body := get(authedApp(t, svc), "/t/root/d/index.md/~/root/d/plans/x.md").Body.String()
	ret := "trail=" + url.QueryEscape("root/d/index.md/~/root/d/plans/x.md") + "&amp;tpane=1"
	for _, want := range []string{
		"/w/root/edit/plans/x.md?" + ret,
		"/w/root/append/plans/x.md?" + ret,
		"/w/root/new?dir=%2Fplans%2F&amp;" + ret,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("canvas affordance missing %q", want)
		}
	}
}

func TestDocumentRoutesKeepReservedCharacters(t *testing.T) {
	const path = "/plans/a #b?%.md"
	const escaped = "/plans/a%20%23b%3F%25.md"
	svc := &fakeReading{doc: domain.Document{Title: "Plan", Path: path}, draft: domain.EditDraft{Path: path, Version: 2}}
	app := authedApp(t, svc)
	body := get(app, "/t/u/~/root/d"+escaped).Body.String()
	for _, action := range []string{"edit", "append"} {
		t.Run(action, func(t *testing.T) {
			target := "/w/root/" + action + escaped
			_, query, ok := strings.Cut(body, `href="`+target+"?")
			query, _, _ = strings.Cut(query, `"`)
			if !ok || !strings.Contains(query, "trail=") || !strings.Contains(query, "&amp;tpane=1") {
				t.Fatalf("missing %s with return trail", target)
			}
			form := get(app, target+"?"+html.UnescapeString(query)).Body.String()
			if !strings.Contains(form, `action="`+target+`"`) || !strings.Contains(form, `href="/t/u/~/root/d`+escaped+`"`) {
				t.Errorf("edit action or return URL lost the filename for query %q", query)
			}
		})
	}
	if !strings.Contains(body, `href="/w/root/raw`+escaped+`"`) {
		t.Fatal("source link lost the filename")
	}
}

func TestEditFormEmbedsTrailContext(t *testing.T) {
	svc := &fakeReading{draft: domain.EditDraft{Path: "/x.md", Version: 3}}
	rest := "root/d/index.md/~/root/d/x.md"
	rec := get(authedApp(t, svc), "/w/root/edit/x.md?trail="+url.QueryEscape(rest)+"&tpane=1")
	body := rec.Body.String()
	for _, want := range []string{
		`name="trail" value="root/d/index.md/~/root/d/x.md"`,
		`name="tpane" value="1"`,
		`href="/t/root/d/index.md/~/root/d/x.md"`, // cancel returns to the canvas
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit form missing %q", want)
		}
	}
}

func TestEditFormDropsMalformedTrail(t *testing.T) {
	svc := &fakeReading{draft: domain.EditDraft{Path: "/x.md", Version: 3}}
	rec := get(authedApp(t, svc), "/w/root/edit/x.md?trail=junk&tpane=9")
	body := rec.Body.String()
	for _, absent := range []string{`name="trail"`, `name="tpane"`} {
		if strings.Contains(body, absent) {
			t.Errorf("malformed trail context must not propagate %s", absent)
		}
	}
	if !strings.Contains(body, `href="/w/root/d/x.md"`) {
		t.Errorf("cancel must fall back to the standalone document page")
	}
}

func TestSaveEditReturnsToTrail(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/x.md"}}
	form := url.Values{
		"version": {"3"}, "body": {"# X"},
		"trail": {"root/d/index.md/~/root/d/x.md"}, "tpane": {"1"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	// The edited doc is already pane 1 → the click algebra focuses it (last
	// pane ⇒ canonical URL, no focus param). The trail survives the save.
	if loc := rec.Header().Get("Location"); loc != "/t/root/d/index.md/~/root/d/x.md" {
		t.Errorf("redirect = %q, want the carried trail", loc)
	}
}

func TestSaveEditReturnsToTrailFocusingEditedPane(t *testing.T) {
	// Editing a non-last pane's doc: the redirect focuses that pane, keeping
	// the panes to its right (an edit is not a navigation, nothing truncates).
	svc := &fakeReading{doc: domain.Document{Path: "/index.md"}}
	form := url.Values{
		"version": {"3"}, "body": {"# X"},
		"trail": {"root/d/index.md/~/root/d/x.md"}, "tpane": {"0"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/edit/index.md", form)
	if loc := rec.Header().Get("Location"); loc != "/t/root/d/index.md/~/root/d/x.md?focus=0" {
		t.Errorf("redirect = %q, want the trail focused on pane 0", loc)
	}
}

func TestSaveEditMalformedTrailFallsBackToDoc(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/x.md"}}
	form := url.Values{
		"version": {"3"}, "body": {"# X"},
		"trail": {"not/a/trail"}, "tpane": {"0"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if loc := rec.Header().Get("Location"); loc != "/w/root/d/x.md" {
		t.Errorf("redirect = %q, want the standalone doc fallback", loc)
	}
}

func TestCreateDocAppendsToTrail(t *testing.T) {
	// Create carried from the canvas: the new doc joins the trail as a pane
	// appended from the originating one — the same algebra as clicking a link.
	svc := &fakeReading{doc: domain.Document{Path: "/plans/new.md"}}
	form := url.Values{
		"path": {"/plans/new.md"}, "body": {"# New"},
		"trail": {"root/d/index.md"}, "tpane": {"0"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/new", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/t/root/d/index.md/~/root/d/plans/new.md" {
		t.Errorf("redirect = %q, want the trail with the new doc appended", loc)
	}
}

func TestAppendDocReturnsToTrail(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Path: "/log.md"}}
	form := url.Values{
		"body":  {"\n- entry"},
		"trail": {"root/d/log.md"}, "tpane": {"0"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/append/log.md", form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/t/root/d/log.md" {
		t.Errorf("redirect = %q, want the carried trail", loc)
	}
}

func TestSaveEditConflictPreservesTrailContext(t *testing.T) {
	// A conflict re-render must keep the hidden trail fields so the eventual
	// successful save still returns to the canvas.
	svc := &fakeReading{publishErr: domain.ErrConflict}
	form := url.Values{
		"version": {"2"}, "body": {"# mine"},
		"trail": {"root/d/x.md"}, "tpane": {"0"},
	}
	rec := postForm(authedApp(t, svc), "/w/root/edit/x.md", form)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `name="trail" value="root/d/x.md"`) {
		t.Errorf("conflict re-render lost the trail context")
	}
}

func TestNormalizeNewPath(t *testing.T) {
	ok := map[string]string{
		"/notes/idea.md": "/notes/idea.md",
		"notes/idea.md":  "/notes/idea.md", // leading slash added
		"  /x.md  ":      "/x.md",          // trimmed
	}
	for in, want := range ok {
		if got, valid := normalizeNewPath(in); !valid || got != want {
			t.Errorf("normalizeNewPath(%q) = %q,%v want %q,true", in, got, valid, want)
		}
	}
	for _, bad := range []string{"", "   ", "/", "/plans/", "/a//b.md"} {
		if _, valid := normalizeNewPath(bad); valid {
			t.Errorf("normalizeNewPath(%q) accepted, want rejected", bad)
		}
	}
}

func TestDirOf(t *testing.T) {
	cases := map[string]string{"/index.md": "/", "/plans/x.md": "/plans/", "/a/b/c.md": "/a/b/"}
	for in, want := range cases {
		if got := dirOf(in); got != want {
			t.Errorf("dirOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// With a change feed, the edit form streams its document's edition so a newer
// one warns before save; a merge re-render watches from the version it will
// publish at. Create and append have no edition to be overtaken.
func TestEditFormStreamsItsEdition(t *testing.T) {
	draft := domain.EditDraft{Path: "/adr/0007.md", Body: "# ADR 7", Version: 7}
	live := func(svc *fakeReading) *echo.Echo {
		return roomApp(t, NewRoom(svc, "soul.demarkus.io", "/index.md").WithLiveEditions(&fakeWatcher{}), markAuthed)
	}

	got := streamURL(get(live(&fakeReading{draft: draft}), "/w/soul.demarkus.io/edit/adr/0007.md").Body.String())
	if want := "/live?editing=1&path=%2Fadr%2F0007.md&v=7&world=soul.demarkus.io"; got != want {
		t.Errorf("edit stream = %q, want %q", got, want)
	}
	merged := &fakeReading{publishCand: &domain.MergeCandidate{Body: "merged", PublishAtVersion: 9}}
	got = streamURL(postForm(live(merged), "/w/root/edit/x.md", url.Values{"version": {"7"}, "body": {"mine"}}).Body.String())
	if !strings.Contains(got, "v=9") {
		t.Errorf("merge re-render stream = %q, want it at v=9", got)
	}
	for _, target := range []string{"/w/soul.demarkus.io/new", "/w/soul.demarkus.io/append/x.md"} {
		rec := get(live(&fakeReading{}), target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", target, rec.Code)
		}
		if got := streamURL(rec.Body.String()); got != "" {
			t.Errorf("%s streams %q, want none", target, got)
		}
	}
	if got := streamURL(get(authedApp(t, &fakeReading{draft: draft}), "/w/soul.demarkus.io/edit/adr/0007.md").Body.String()); got != "" {
		t.Errorf("without a feed the form streams %q", got)
	}
}

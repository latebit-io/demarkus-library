package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestSchemeSwitchStoresChoice(t *testing.T) {
	app := echo.New()
	SchemeRoutes(app, CookieConfig{Secure: true})
	cases := []struct {
		name, choice, referer string
		htmx                  bool
		code                  int
		cookie, back          string // cookie "" ⇒ cleared
	}{
		{name: "dark pins", choice: "dark", referer: "http://room.test/t/w.io/d/a.md?reader=0",
			code: http.StatusSeeOther, cookie: "dark", back: "/t/w.io/d/a.md?reader=0"},
		{name: "light pins", choice: "light", referer: "http://room.test/t/u",
			code: http.StatusSeeOther, cookie: "light", back: "/t/u"},
		{name: "auto clears", choice: "auto", referer: "http://room.test/t/u",
			code: http.StatusSeeOther, back: "/t/u"},
		{name: "no referer lands home", choice: "dark", code: http.StatusSeeOther, cookie: "dark", back: "/"},
		{name: "foreign path lands home", choice: "dark", referer: "http://room.test//evil.example/x",
			code: http.StatusSeeOther, cookie: "dark", back: "/"},
		{name: "htmx stays put", choice: "light", referer: "http://room.test/t/u", htmx: true,
			code: http.StatusNoContent, cookie: "light"},
		{name: "unknown scheme refused", choice: "sepia", referer: "http://room.test/t/u", code: http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/scheme", strings.NewReader(url.Values{"scheme": {c.choice}}.Encode()))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
			if c.referer != "" {
				req.Header.Set("Referer", c.referer)
			}
			if c.htmx {
				req.Header.Set("HX-Request", "true")
			}
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			if rec.Code != c.code {
				t.Fatalf("code = %d, want %d", rec.Code, c.code)
			}
			ck := responseCookie(rec, schemeCookie)
			if c.code == http.StatusBadRequest {
				if ck != nil {
					t.Errorf("refused choice still set %v", ck)
				}
				return
			}
			if loc := rec.Header().Get("Location"); loc != c.back {
				t.Errorf("Location = %q, want %q", loc, c.back)
			}
			if c.cookie == "" {
				if !cookieCleared(rec, schemeCookie) {
					t.Errorf("auto left the cookie: %v", ck)
				}
				return
			}
			if ck == nil || ck.Value != c.cookie || ck.MaxAge <= 0 || !ck.Secure || !ck.HttpOnly {
				t.Errorf("cookie = %v, want lasting, Secure, HttpOnly %q", ck, c.cookie)
			}
		})
	}
}

// The choice is on <html> in the first response, so the first paint has it,
// and the switch shows which one is pressed.
func TestPagesRenderReaderScheme(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "X", Path: "/x.md", HTML: "<p>x</p>"}}
	app := readingApp(t, svc)
	cases := []struct{ cookie, want string }{
		{cookie: "", want: "auto"},
		{cookie: "dark", want: "dark"},
		{cookie: "light", want: "light"},
		{cookie: "sepia", want: "auto"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/t/w.io/d/x.md", http.NoBody)
		if c.cookie != "" {
			req.AddCookie(&http.Cookie{Name: schemeCookie, Value: c.cookie})
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		body := rec.Body.String()
		if !strings.Contains(body, `<html lang="en" data-scheme="`+c.want+`">`) {
			t.Errorf("cookie %q: <html> does not carry data-scheme=%q", c.cookie, c.want)
		}
		pressed := regexp.MustCompile(`value="(\w+)" title="[^"]*" aria-pressed="true"`).FindAllStringSubmatch(body, -1)
		if len(pressed) != 1 || pressed[0][1] != c.want {
			t.Errorf("cookie %q: pressed = %v, want only %q", c.cookie, pressed, c.want)
		}
	}
}

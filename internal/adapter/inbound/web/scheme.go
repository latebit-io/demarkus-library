package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
)

// The reader's color scheme: auto follows the OS, light or dark pins it. A
// cookie rather than script storage, so the server renders the choice on
// <html> and the first paint is already right.

const (
	schemeCookie = "demarkus_library_scheme"
	schemeAuto   = "auto"
	schemeTTL    = 365 * 24 * time.Hour
)

var (
	readerSchemes = []string{schemeAuto, "light", "dark"}
	schemeCard    = authCookie{name: schemeCookie, path: "/"} // the page reads <html data-scheme>, never the cookie
)

// readerScheme is the request's chosen scheme: auto when unset or unknown.
func readerScheme(c *echo.Context) string {
	cookie, err := c.Cookie(schemeCookie)
	if err != nil || !slices.Contains(readerSchemes, cookie.Value) {
		return schemeAuto
	}
	return cookie.Value
}

// SchemeRoutes registers the nav switch outside the turnstile: a preference
// carries nothing to protect, and CSRF still guards the POST.
func SchemeRoutes(e *echo.Echo, cookies CookieConfig) {
	e.POST("/scheme", setScheme(cookies.Secure))
}

// setScheme stores the choice. htmx gets 204 (islands.js repaints in place);
// a plain post returns to the page it came from.
func setScheme(secure bool) echo.HandlerFunc {
	return func(c *echo.Context) error {
		choice := c.FormValue("scheme")
		if !slices.Contains(readerSchemes, choice) {
			return echo.NewHTTPError(http.StatusBadRequest, "scheme must be auto, light or dark")
		}
		if choice == schemeAuto {
			schemeCard.clear(c)
		} else {
			schemeCard.set(c, choice, time.Now().Add(schemeTTL), secure)
		}
		if c.Request().Header.Get("HX-Request") != "" {
			return c.NoContent(http.StatusNoContent)
		}
		return c.Redirect(http.StatusSeeOther, schemeReturn(c.Request().Referer()))
	}
}

// schemeReturn is the referring page's path, kept inside the app.
func schemeReturn(referer string) string {
	ref, err := url.Parse(referer)
	if err != nil {
		return "/"
	}
	return cmp.Or(sanitizeReturnTo(ref.RequestURI()), "/")
}

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

type contributorView struct {
	domain.Contributions
	People, Agents []*contributor
	DocumentURL    string
	Problem        string
}

// Template word breaks let long emails wrap without changing what gets copied.
func creditParts(name string) []string {
	local, host, ok := strings.Cut(name, "@")
	if !ok {
		return []string{name}
	}
	return append(strings.SplitAfter(local, "+"), "@"+host)
}

type contributorGroup struct {
	Label, With, Missing string
	Members              []*contributor
}

func (v contributorView) Groups() []contributorGroup {
	return []contributorGroup{
		{"People", "With", "No agent recorded", v.People},
		{"Writing agents", "By", "No user recorded", v.Agents},
	}
}

type contributor struct {
	Name    string
	Count   int
	Credits []*creditLine
}

type creditLine struct {
	With     string
	Versions []int
}

// Preserve most-recent-first order in both directions. An agent can work
// with several people, and the same person can use different agents.
func contributorsBy(editions []domain.EditionCredit, field string) []*contributor {
	var members []*contributor
	names := make(map[string]*contributor)
	lines := make(map[[2]string]*creditLine)
	for _, edition := range editions {
		if edition.Unavailable {
			continue
		}
		name, with := edition.User, edition.Agent
		if field == "agent" {
			name, with = with, name
		}
		if name == "" {
			continue
		}
		member := names[name]
		if member == nil {
			member = &contributor{Name: name}
			members = append(members, member)
			names[name] = member
		}
		member.Count++
		pair := [2]string{name, with}
		line := lines[pair]
		if line == nil {
			line = &creditLine{With: with}
			member.Credits = append(member.Credits, line)
			lines[pair] = line
		}
		line.Versions = append(line.Versions, edition.Version)
	}
	return members
}

// Contributors serves a finite stream on demand. The normal room deadline still
// applies, with time left to offer a retry if the world is slow.
func (h *ReadingHandler) Contributors(c *echo.Context) error {
	if crossSiteStream(c) {
		return c.NoContent(http.StatusForbidden)
	}
	ref := domain.Ref{World: c.Param("world"), Path: "/" + c.Param("*")}
	if domain.IsListingPath(ref.Path) || domain.IsVersionPath(ref.Path) {
		return c.NoContent(http.StatusBadRequest)
	}
	through := 0
	if v := c.QueryParam("through"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return c.NoContent(http.StatusBadRequest)
		}
		through = n
	}
	out, err := openSSE(c, sseRegions{"credits": {"find .contributor-body", "innerHTML"}})
	if err != nil {
		return err
	}
	defer out.close()
	ctx, cancel := context.WithTimeout(c.Request().Context(), 25*time.Second)
	defer cancel()
	// A warm history can finish in a single frame.
	nextUpdate := time.Now().Add(200 * time.Millisecond)
	progress := func(checked, total int) {
		if time.Now().Before(nextUpdate) {
			return
		}
		nextUpdate = time.Now().Add(200 * time.Millisecond)
		if !out.send("credits", fmt.Sprintf("Checking editions… %d of %d", checked, total)) {
			cancel()
		}
	}
	credits, err := h.reading.Contributors(ctx, ref, through, progress)
	view := contributorView{Contributions: credits, DocumentURL: docRoute(ref.World, ref.Path)}
	switch {
	case errors.Is(err, context.Canceled):
		return nil
	case errors.Is(err, domain.ErrUnauthorized):
		view.Problem = "This edition history is unavailable to your account."
	case errors.Is(err, domain.ErrNotFound):
		view.Problem = "No edition history is available for this document."
	case err != nil || len(credits.Editions) == 0:
		view.Problem = "Couldn’t read the edition history."
	default:
		view.People = contributorsBy(credits.Editions, "user")
		view.Agents = contributorsBy(credits.Editions, "agent")
	}
	// Historical documents follow the same trail and Reader rules as links
	// in the article, even if Details is open on an earlier pane.
	markup := fragment(c, "contributor-list", view)
	if t := currentTrail(c); t.Focus >= 0 {
		from := t.Focus
		if t.Reader >= 0 {
			from = t.Reader
		} else if t.Meta >= 0 {
			from = t.Meta
		}
		markup = trailizeLinks(markup, t, from, t.Reader >= 0)
	}
	out.send("credits", markup)
	out.finish()
	return nil
}

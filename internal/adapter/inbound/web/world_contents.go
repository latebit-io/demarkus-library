package web

import (
	"cmp"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

const worldContentsPath = "/u/contents"

// The floor may be beside a document which has focus. Its links must
// continue from the card's own pane, even after a reader follows one.
func worldContentsURL(world string, t trail, idx int) string {
	query := trailQuery(t, idx)
	query.Set("world", world)
	return worldContentsPath + "?" + query.Encode()
}

// WorldContents serves an expanded card from this reader's floor sample.
// Never resolve a host supplied by the caller or read an external portal.
func (h SpatialHandler) WorldContents(c *echo.Context) error {
	if !wantsFragment(c.Request()) {
		return c.Redirect(http.StatusSeeOther, "/t/u")
	}
	t, err := trailFromQuery(c.QueryParams())
	if err != nil || t.Panes[t.Focus] != (paneAddr{Kind: paneFloor}) {
		return echo.NewHTTPError(http.StatusBadRequest, "Expected a universe pane.")
	}
	floor, err := h.maps.FloorCached(c.Request().Context())
	if err != nil {
		return presentRoomError(c, err, h.terms.UniverseLower())
	}
	world := c.QueryParam("world")
	for i := range floor.Worlds {
		fw := &floor.Worlds[i]
		if fw.World.Name == world && !fw.Portal && !fw.Err {
			vm := worldContents(fw, t)
			vm.Connections = linkedWorlds(world, floor, t)
			return c.Render(http.StatusOK, "world-contents", vm)
		}
	}
	return echo.NewHTTPError(http.StatusNotFound, "World contents unavailable.")
}

type worldContentsVM struct {
	World                 string
	Sections              []worldSectionVM
	Documents             []worldDocumentVM
	Connections           []cardLink
	Sample                string
	IndexURL, MapURL, URL string
}

type worldSectionVM struct {
	Key, Label, URL string
	Count           int
}

type worldDocumentVM struct {
	Link                  previewLinkVM
	Section, Path, Status string
}

// The floor determines which neighbours can be named and entered. Never
// turn a raw edge into a link to an unlisted or unreadable world.
func linkedWorlds(world string, floor domain.Floor, t trail) []cardLink {
	out, in := worldLinks(floor.Edges)
	var links []cardLink
	for _, fw := range floor.Worlds {
		name := fw.World.Name
		if fw.Err || fw.Portal {
			continue
		}
		var hint string
		switch {
		case out[world][name] && in[world][name]:
			hint = "Links both ways with " + name
		case out[world][name]:
			hint = "Links to " + name
		case in[world][name]:
			hint = "Linked from " + name
		default:
			continue
		}
		links = append(links, cardLink{
			Label: cmp.Or(indexTitle(fw.Docs), name), Hint: hint,
			URL: trailDocLink(domain.Ref{World: name, Path: "/"}, t, t.Focus),
		})
	}
	return links
}

// Section counts and the filter refer to exactly the same sample. The
// world's reported total can be far larger than the list on the card.
func worldContents(fw *domain.FloorWorld, t trail) worldContentsVM {
	world := fw.World.Name
	docs := contentDocs(fw.Docs)
	open := func(path string) string {
		return trailDocLink(domain.Ref{World: world, Path: path}, t, t.Focus)
	}
	vm := worldContentsVM{
		World:  world,
		URL:    open("/"),
		MapURL: worldMapRoute(world),
	}
	if fw.Truncated {
		vm.Sample = plural(len(docs), "document") + " in this preview"
		if fw.Total > len(docs) {
			vm.Sample = fmt.Sprintf("%d of %d documents in this preview", len(docs), fw.Total)
		}
	}
	root := len(docs)
	for _, group := range worldDirectories(docs) {
		vm.Sections = append(vm.Sections, worldSectionVM{
			Key: group.Dir, Label: group.Dir, URL: open(group.ListPath), Count: group.More,
		})
		root -= group.More
	}
	if root > 0 && len(vm.Sections) > 0 {
		vm.Sections = append(vm.Sections, worldSectionVM{Key: "/", Label: "At root", URL: vm.URL, Count: root})
	}
	vm.Documents = make([]worldDocumentVM, 0, len(docs))
	for _, d := range docs {
		ref := domain.Ref{World: world, Path: d.Path}
		target := open(d.Path)
		if d.Path == "/index.md" {
			vm.IndexURL = target
		}
		vm.Documents = append(vm.Documents, worldDocumentVM{
			Link: previewLink(ref, cardDocTitle(d), target),
			Path: d.Path, Section: cmp.Or(domain.TopDir(d.Path), "/"), Status: d.Status,
		})
	}
	return vm
}

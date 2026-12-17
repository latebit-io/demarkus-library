package web

import (
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// rewriteLinks turns demarkus links in a rendered HTML fragment into in-app
// routes. Relative and absolute world paths stay in the current world
// (/w/<world>/d/<path>, resolved against basePath for relative links); a
// mark://<world-or-host>/<path> link crosses to its target world — this is
// what makes the distributed knowledge graph traversable from the reading
// room. External links (http/https/mailto/tel), in-page anchors, and
// unparseable hrefs are left untouched. This is a web-adapter concern: only
// this layer knows the URL scheme, so the core and markdown adapter stay
// free of it.
//
// On any parse failure it returns the fragment unchanged — link rewriting is an
// enhancement, never a reason to fail a render.
//
// It also returns the in-universe document targets it resolved — the
// render-time observed-links map (R3; ADR 0005 §16). Resolution is already
// done here, so collecting the edges is free; the caller feeds them to the
// core's edge store, which backs backlinks and the graph pane without any
// broker dependency. Listings (dirs), anchors, and external links are not
// document edges and are omitted.
func rewriteLinks(fragment, world, basePath string) (string, []domain.Ref) {
	out, links := rewriteDocumentLinks(fragment, world, basePath)
	return out, links.order
}

// Keep the first mention of each document. The graph sorts by path, but
// the reader should see the author's wording and order in the dock.
type documentLinks struct {
	order  []domain.Ref
	labels map[domain.Ref]string
}

func rewriteDocumentLinks(fragment, world, basePath string) (string, documentLinks) {
	var links documentLinks
	out, err := rewriteFragment(fragment, func(n *html.Node) { links.rewriteNode(n, world, basePath) })
	if err != nil {
		return fragment, documentLinks{}
	}
	return out, links
}

func (links *documentLinks) record(ref domain.Ref, anchor *html.Node) {
	if links.labels == nil {
		links.labels = make(map[domain.Ref]string)
	}
	if _, seen := links.labels[ref]; !seen {
		links.order = append(links.order, ref)
		links.labels[ref] = textContent(anchor)
	}
}

// catalogPath matches a bare world path (no whitespace, leading slash) — the
// shape of the Path column the LOOKUP catalog table emits as plain text.
var catalogPath = regexp.MustCompile(`^/\S+$`)

// linkifyCatalogPaths makes the LOOKUP catalog table click-through: a table
// cell whose entire text is a world path becomes a /w/<world>/d/<path> link
// into the searched world. LOOKUP returns the path as plain text (not a
// markdown link), so this is the catalog's counterpart to rewriteLinks.
// Returns the fragment unchanged on any parse failure.
func linkifyCatalogPaths(fragment, world string) string {
	out, err := rewriteFragment(fragment, func(n *html.Node) { linkifyNode(n, world) })
	if err != nil {
		return fragment
	}
	return out
}

func linkifyNode(n *html.Node, world string) {
	// Scope the column rules to LOOKUP results, never tables in prose.
	if n.DataAtom == atom.Table {
		setClass(n, "catalog")
	}
	if n.DataAtom == atom.Td && n.FirstChild != nil && n.FirstChild == n.LastChild &&
		n.FirstChild.Type == html.TextNode {
		if p := strings.TrimSpace(n.FirstChild.Data); catalogPath.MatchString(p) {
			a := &html.Node{Type: html.ElementNode, DataAtom: atom.A, Data: "a",
				Attr: []html.Attribute{{Key: "href", Val: docRoute(world, p)}}}
			a.AppendChild(&html.Node{Type: html.TextNode, Data: p})
			n.RemoveChild(n.FirstChild)
			n.AppendChild(a)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		linkifyNode(c, world)
	}
}

func (links *documentLinks) rewriteNode(n *html.Node, world, basePath string) {
	if n.Type == html.ElementNode && n.DataAtom == atom.A {
		for i, attr := range n.Attr {
			if attr.Key == "href" {
				route, ref, isDoc := rewriteHref(attr.Val, world, basePath)
				n.Attr[i].Val = route
				if isDoc {
					links.record(ref, n)
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		links.rewriteNode(c, world, basePath)
	}
}

// rewriteHref maps a single href to an in-app route, or returns it unchanged
// if it is external or not a demarkus link. It also returns the resolved
// in-universe document target and whether the link is one: isDoc is true only
// for a document (not a listing/dir, anchor, or external link), so the caller
// records a clean document-to-document edge for the observed-links map.
func rewriteHref(href, world, basePath string) (string, domain.Ref, bool) {
	target, ok := domain.ResolveHref(href, world, basePath)
	if !ok {
		return href, domain.Ref{}, false
	}
	rewritten := docRoute(target.World, target.Path)
	if target.Fragment != "" {
		rewritten += "#" + target.Fragment
	}
	// A document edge is a concrete path, never a listing: those are the
	// nodes backlinks and the graph pane connect.
	return rewritten, target.Ref, !domain.IsListingPath(target.Path)
}

// Routes take decoded document paths. Keep their directory slashes and
// escape filename characters that would otherwise start a query or fragment.
func documentRoute(world, action, path string) string {
	return "/w/" + url.PathEscape(world) + "/" + action + (&url.URL{Path: path}).EscapedPath()
}

func docRoute(world, worldPath string) string {
	return documentRoute(world, "d", worldPath)
}

// worldMapRoute is the shared permalink behind the nav, cards and map overlay.
func worldMapRoute(world string) string {
	return "/w/" + url.PathEscape(world) + "/u"
}

// graphRoute is a document's reference-graph permalink.
func graphRoute(world, worldPath string) string {
	return documentRoute(world, "g", worldPath)
}

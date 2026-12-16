package web

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// trailizeLinks is the per-request post-process the trail engine's cache
// design depends on (ADR 0005 decision 9): pane HTML is cached with plain
// /w/ document routes, and this pass rewrites each one into the link's
// post-click trail URL — truncation, dedup, and the depth cap are all baked
// into the href, so the link IS the state transition and the client stays
// logic-free (ADR 0003). The link whose target is the pane open to the
// right gets class="active-link": the highlighted links are the breadcrumb.
//
// Routes that are not pane addresses (versions, raw, external, anchors)
// pass through untouched — they escape the trail deliberately. Returns the
// fragment unchanged on any parse failure.
//
// When reader is set (the overlay's body, R4), prose targets (doc/tag) keep
// the overlay open on the newly focused pane — persist-on-navigate, the
// feature's whole point — while non-prose targets (graph/floor) exit it.
func trailizeLinks(fragment string, t trail, paneIdx int, reader bool) string {
	out, err := rewriteFragment(fragment, func(n *html.Node) { trailizeNode(n, t, paneIdx, reader) })
	if err != nil {
		return fragment
	}
	return out
}

// paneBody is the last step of every pane body: preview cards on /w/ links,
// then those links pointed along the trail. The journal tail renders its
// growth through it too, so what it adds matches a reload.
func paneBody(content string, t trail, paneIdx int, reader bool) string {
	return trailizeLinks(previewize(content), t, paneIdx, reader)
}

func trailizeNode(n *html.Node, t trail, paneIdx int, reader bool) {
	if n.Type == html.ElementNode && n.DataAtom == atom.A {
		for i, attr := range n.Attr {
			if attr.Key != "href" {
				continue
			}
			addr, frag, ok := paneAddrFromRoute(attr.Val)
			if !ok {
				continue
			}
			next := trailAfterClick(t, paneIdx, addr)
			if reader && (addr.Kind == paneDoc || addr.Kind == paneTag) {
				n.Attr[i].Val = trailReaderURL(next, next.Focus)
			} else {
				n.Attr[i].Val = trailURL(next)
			}
			if frag != "" {
				n.Attr[i].Val += "#" + frag
			}
			if paneIdx+1 < len(t.Panes) && addr == t.Panes[paneIdx+1] {
				setClass(n, "active-link")
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		trailizeNode(c, t, paneIdx, reader)
	}
}

// paneAddrFromRoute decodes an in-app /w/<world>/(d|tags)/<value> href into
// a pane address, returning any #fragment separately.
// anchorDocAddr is the in-app document or listing an anchor's /w/ href points
// at; ok is false for any other link. Callers split documents from listings.
func anchorDocAddr(n *html.Node) (paneAddr, bool) {
	for _, a := range n.Attr {
		if a.Key == "href" {
			addr, _, ok := paneAddrFromRoute(a.Val)
			return addr, ok && addr.Kind == paneDoc
		}
	}
	return paneAddr{}, false
}

func paneAddrFromRoute(href string) (paneAddr, string, bool) {
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return paneAddr{}, "", false
	}
	rest, ok := strings.CutPrefix(u.Path, "/w/")
	if !ok {
		return paneAddr{}, "", false
	}
	world, tail, ok := strings.Cut(rest, "/")
	if !ok || world == "" {
		return paneAddr{}, "", false
	}
	if dec, err := url.PathUnescape(world); err == nil {
		world = dec
	}
	// Same per-kind value rules as the /t/ chunk parser — shared via
	// paneAddrFromParts so the two decoders stay in lockstep.
	kind, value, ok := strings.Cut(tail, "/")
	if !ok {
		return paneAddr{}, "", false
	}
	addr, ok := paneAddrFromParts(world, kind, value)
	if !ok {
		return paneAddr{}, "", false
	}
	return addr, u.Fragment, true
}

// setClass appends a class to the element (post-sanitizer injection — this
// pass adds only our own fixed token).
func setClass(n *html.Node, class string) {
	for i, attr := range n.Attr {
		if attr.Key == "class" {
			if !strings.Contains(" "+attr.Val+" ", " "+class+" ") {
				n.Attr[i].Val = attr.Val + " " + class
			}
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "class", Val: class})
}

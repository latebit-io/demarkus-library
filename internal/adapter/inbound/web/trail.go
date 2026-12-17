package web

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The trail (ADR 0005 decisions 1–4): the reading room's spatial state is a
// single path of panes, root → focus, owned entirely by the URL. This file
// is the codec and the click algebra — pure functions, no I/O. The format is
// a public contract agents mint and parse (decision 14; spec published
// in-universe at /.well-known/library/trails.md):
//
//	/t/<pane>/~/<pane>/~/<pane>?focus=<i>
//
// where each pane chunk is the tail of the pane's standalone /w/ route —
// <world>/d/<path> for a document (trailing slash = the stacks) or
// <world>/tags/<tag> for a catalog tag page. `~` is a reserved separator
// segment; paths keep raw slashes (no %2F for ingress to mangle); focus is
// 0-based and defaults to the last pane. A chunk ending in a slash (a
// listing, a world map) is followed by `~~` instead, so no URL holds `//`:
// slash-merging proxies would turn it into a 400.
const (
	// maxPanes caps trail depth (decision 1). An append past the cap drops
	// the oldest pane; a hand-minted URL past it is rejected.
	maxPanes = 10
	// trailSep is the reserved separator segment between pane chunks.
	trailSep = "~"
	// trailListingSep follows a chunk that ends in a slash; the slash is
	// the separator's own, restored on parse.
	trailListingSep = "~~"
)

// Pane address kinds — the path segment that names them in both /w/ routes
// and trail chunks; paneKinds (pane_kinds.go) describes each. paneFloor is the
// universe view (pane zero, ADR 0005 decision 4): a single-segment chunk with
// no world — the floor IS the whole universe.
const (
	paneDoc = "d"
	paneTag = "tags"
	// paneFloor is the universe view (pane zero, ADR 0005 decision 4). The
	// bare "u" chunk (no world) is the whole-universe floor; "<world>/u/" is
	// that world's map — the same component one zoom in (the world-view zoom
	// level). World distinguishes the two.
	paneFloor = "u"
	// paneGraph is the graph neighborhood pane (R3; ADR 0005 decisions 4/5):
	// a document and its observed links/backlinks, rendered as SSR SVG, that
	// continues the trail. Same value rule as paneDoc — the chunk tail is
	// <world>/g/<path>.
	paneGraph = "g"
	// paneLibrarian is the AI librarian pane (Phase 4): the reader's
	// conversation with the librarian, joining the canvas so the trail is its
	// context. Like the bare floor it is a single-segment chunk with no world
	// or value — the URL names the pane, never the conversation (server-side,
	// session-keyed state), so shared trails stay shareable without leaking
	// chat: the recipient sees their own librarian.
	paneLibrarian = "a"
	// Activity has no world in its address. A shared trail lists only
	// changes visible to the reader opening it.
	paneActivity = "v"
)

// paneAddr addresses one pane: a document (or listing) in a world, or a
// world's tag page. Value is the doc path (leading slash) or the tag.
type paneAddr struct {
	Kind  string
	World string
	Value string
}

// trail is the parsed spatial state: the pane path, which pane holds the
// reader's attention (margin + live fetch), and which pane (if any) is open
// in the reader overlay (R4).
type trail struct {
	Panes  []paneAddr
	Focus  int
	Reader int // pane index shown in the reader overlay; -1 = no overlay
	Meta   int // pane index whose catalog record shows in the metadata overlay; -1 = none
}

var errBadTrail = errors.New("malformed trail")

// Forms and stream queries already encode their fields. During a rolling
// upgrade old peers expect raw document paths there, except for separators.
type trailFormat int

const (
	trailPath trailFormat = iota
	trailField
)

func parseTrail(rest, focusParam, readerParam string) (trail, error) {
	return trailPath.parse(rest, focusParam, readerParam)
}

func parseTrailField(value, focus string) (trail, error) {
	if path, ok := strings.CutPrefix(value, "/t/"); ok {
		return parseTrail(path, focus, "")
	}
	return trailField.parse(value, focus, "")
}

func (format trailFormat) parse(rest, focusParam, readerParam string) (trail, error) {
	var t trail
	for _, chunk := range trailChunks(rest) {
		addr, err := format.parsePaneChunk(chunk)
		if err != nil {
			return trail{}, err
		}
		t.Panes = append(t.Panes, addr)
	}
	if len(t.Panes) > maxPanes {
		return trail{}, errBadTrail
	}
	t.Focus = len(t.Panes) - 1
	if focusParam != "" {
		if i, err := strconv.Atoi(focusParam); err == nil {
			t.Focus = max(0, min(i, len(t.Panes)-1))
		}
	}
	// Reader overlay (R4): a presentation lens addressed by ?reader=<paneIndex>,
	// orthogonal to focus. It is a pure lens — opening it must NOT relayout the
	// canvas behind, so Reader does not touch Focus. The overlay reuses the
	// addressed pane's already-fetched document (focused-live OR cached — every
	// pane is read in the handler loop), so no extra world read and the
	// single-live-read invariant (ADR 0005 d9) still holds. Only prose panes
	// (doc/listing/tag) overlay; a floor/graph pane is just a bigger SVG,
	// deferred past v1. Out-of-range, non-prose, or junk ⇒ no overlay (-1),
	// never a 400 — a stale shared link degrades to the canvas.
	t.Reader = -1
	if readerParam != "" {
		if i, err := strconv.Atoi(readerParam); err == nil && i >= 0 && i < len(t.Panes) {
			if k := t.Panes[i].Kind; k == paneDoc || k == paneTag {
				t.Reader = i
			}
		}
	}
	t.Meta = -1
	return t, nil
}

// withMeta applies the ?meta=<paneIndex> overlay param — the metadata lens
// (same family as the reader lens): the addressed doc pane's catalog record
// as an overlay, orthogonal to focus. Only real documents carry a record
// (listings/tags/floor have no margin data). Out-of-range, non-doc, or junk
// ⇒ no overlay, never an error — a stale link degrades to the canvas.
func (t trail) withMeta(param string) trail {
	t.Meta = -1
	if param != "" {
		if i, err := strconv.Atoi(param); err == nil && i >= 0 && i < len(t.Panes) &&
			t.Panes[i].Kind == paneDoc && !domain.IsListingPath(t.Panes[i].Value) {
			t.Meta = i
		}
	}
	return t
}

// trailChunks splits a trail remainder at its separator segments. `~~` is
// read as an empty segment then `~`, the legacy "d//~/" form, so both
// restore the chunk's trailing slash.
func trailChunks(rest string) []string {
	var chunks, segs []string
	for seg := range strings.SplitSeq(rest, "/") {
		switch seg {
		case trailListingSep:
			segs = append(segs, "")
			fallthrough
		case trailSep:
			chunks = append(chunks, strings.Join(segs, "/"))
			segs = segs[:0]
		default:
			segs = append(segs, seg)
		}
	}
	return append(chunks, strings.Join(segs, "/"))
}

// parsePaneChunk decodes one <world>/<kind>/<value> chunk, or the bare
// "u" floor chunk.
func (format trailFormat) parsePaneChunk(chunk string) (paneAddr, error) {
	if paneKinds[chunk].bare {
		return paneAddr{Kind: chunk}, nil
	}
	world, rest, ok := strings.Cut(chunk, "/")
	if !ok || world == "" {
		return paneAddr{}, errBadTrail
	}
	kind, raw, ok := strings.Cut(rest, "/")
	if !ok {
		return paneAddr{}, errBadTrail
	}
	// The separators have been split off. Decode each field just once:
	// %7E names a literal tilde, %257E names the three characters %7E.
	world, err := url.PathUnescape(world)
	if err != nil || strings.Contains(world, "/") {
		return paneAddr{}, errBadTrail
	}
	value, err := format.decodeValue(kind, raw)
	if err != nil {
		return paneAddr{}, errBadTrail
	}
	switch kind {
	case paneFloor:
		// A world map is addressed by its world alone.
		if value != "" {
			return paneAddr{}, errBadTrail
		}
		return paneAddr{Kind: paneFloor, World: world}, nil
	case paneDoc, paneGraph:
		// An empty value names the world-root listing.
		return paneAddr{Kind: kind, World: world, Value: "/" + value}, nil
	case paneTag:
		// Even an escaped slash would turn a tag into multiple segments.
		if value == "" || strings.Contains(value, "/") {
			return paneAddr{}, errBadTrail
		}
		return paneAddr{Kind: paneTag, World: world, Value: value}, nil
	default:
		return paneAddr{}, errBadTrail
	}
}

// Form and query decoding already restored the literal percent signs in
// document names. Only whole separator segments need a second pass.
func (format trailFormat) decodeValue(kind, raw string) (string, error) {
	if format == trailPath || (kind != paneDoc && kind != paneGraph) {
		return url.PathUnescape(raw)
	}
	if !strings.Contains(raw, "%7E") {
		return raw, nil
	}
	segments := strings.Split(raw, "/")
	for i, segment := range segments {
		switch segment {
		case "%7E":
			segments[i] = trailSep
		case "%7E%7E":
			segments[i] = trailListingSep
		}
	}
	return strings.Join(segments, "/"), nil
}

// PathEscape leaves tildes alone. A whole segment named like a trail
// separator needs escaping too, while slashes between segments stay raw.
func trailSegment(segment string) string {
	switch segment {
	case trailSep:
		return "%7E"
	case trailListingSep:
		return "%7E%7E"
	default:
		return url.PathEscape(segment)
	}
}

func trailBasePath(t trail) string { return "/t/" + trailPath.encode(t) }

// The public URL and the carried field share the same chunk boundaries.
func (format trailFormat) encode(t trail) string {
	chunks := make([]string, len(t.Panes))
	for i, p := range t.Panes {
		chunks[i] = format.paneChunk(p)
		switch {
		case i == len(t.Panes)-1:
		case strings.HasSuffix(chunks[i], "/"):
			chunks[i] += trailListingSep
		default:
			chunks[i] += "/" + trailSep
		}
	}
	return strings.Join(chunks, "/")
}

// trailURL encodes the trail back to its URL. focus is omitted when it is
// the default (last pane) so plain append-clicks share the canonical form.
func trailURL(t trail) string {
	u := trailBasePath(t)
	if t.Focus != len(t.Panes)-1 {
		u += "?focus=" + strconv.Itoa(t.Focus)
	}
	return u
}

// trailReaderURL encodes the trail with the reader overlay open on pane
// `reader` (0-based); reader < 0 yields the bare trail (the close URL). Reader
// is orthogonal to focus (the overlay is a lens, not a navigation), so the
// existing non-default focus is preserved alongside it — opening or closing
// the overlay never relayouts the canvas behind. This is the only URL builder
// that emits ?reader=; trailURL stays reader-free (the canonical canvas URL),
// so every existing click closes the overlay.
func trailReaderURL(t trail, reader int) string {
	return trailOverlayURL(t, "reader", reader)
}

// trailMetaURL encodes the trail with the metadata overlay open on pane
// `meta` — the record twin of trailReaderURL, and like it the only builder
// that emits ?meta=; every ordinary click closes the overlay.
func trailMetaURL(t trail, meta int) string {
	return trailOverlayURL(t, "meta", meta)
}

// trailOverlayURL is the shared skeleton of the overlay-lens URL builders:
// the base path, a non-default focus, and one overlay param. idx < 0 yields
// the bare trail (the close URL).
func trailOverlayURL(t trail, param string, idx int) string {
	u := trailBasePath(t)
	params := make([]string, 0, 2)
	if t.Focus != len(t.Panes)-1 {
		params = append(params, "focus="+strconv.Itoa(t.Focus))
	}
	if idx >= 0 {
		params = append(params, param+"="+strconv.Itoa(idx))
	}
	if len(params) > 0 {
		u += "?" + strings.Join(params, "&")
	}
	return u
}

// editReturnQuery encodes the trail context the canvas' edit affordances carry
// (the `trail` + `tpane` query params): the pane path as a /t/* remainder plus
// the originating pane index. returnTrail (edit.go) is the matching decoder.
func editReturnQuery(t trail, idx int) string {
	return "trail=" + url.QueryEscape(trailRest(t)) + "&tpane=" + strconv.Itoa(idx)
}

// A literal "%7E" or "%7E%7E" segment is ambiguous in the old field
// format. Carry a full escaped path only for those previously unrepresentable
// names. An older peer rejects the leading slash instead of reading a namesake.
func trailRest(t trail) string {
	for _, p := range t.Panes {
		if (p.Kind == paneDoc || p.Kind == paneGraph) && strings.Contains(p.Value, "/%7E") {
			for segment := range strings.SplitSeq(p.Value, "/") {
				if segment == "%7E" || segment == "%7E%7E" {
					return trailBasePath(t)
				}
			}
		}
	}
	return trailField.encode(t)
}

// A stream or fragment keeps its links relative to the pane it belongs
// to, even when the reader has moved focus elsewhere on the trail.
func trailQuery(t trail, idx int) url.Values {
	return url.Values{"trail": {trailRest(t)}, "idx": {strconv.Itoa(idx)}}
}

func trailFromQuery(query url.Values) (trail, error) {
	return parseTrailField(query.Get("trail"), query.Get("idx"))
}

// trailDocLink is the URL of a link to doc from pane idx: the click algebra's
// trail with the document focused.
func trailDocLink(doc domain.Ref, t trail, idx int) string {
	return trailURL(trailAfterClick(t, idx, paneAddr{Kind: paneDoc, World: doc.World, Value: doc.Path}))
}

// paneChunk encodes one pane address as its chunk (no leading slash).
func (format trailFormat) paneChunk(p paneAddr) string {
	if paneKinds[p.Kind].bare && p.World == "" {
		return p.Kind
	}
	prefix := trailSegment(p.World) + "/" + p.Kind
	switch p.Kind {
	case paneFloor:
		return prefix + "/"
	case paneTag:
		return prefix + "/" + trailSegment(p.Value)
	default:
		segments := strings.Split(p.Value, "/")
		for i, segment := range segments {
			if format == trailPath || segment == trailSep || segment == trailListingSep {
				segments[i] = trailSegment(segment)
			}
		}
		return prefix + strings.Join(segments, "/")
	}
}

// trailAfterClick is the click algebra (decision 2): a link in pane idx
// truncates everything right of it and appends the target, focusing it — a
// target already on the path is focused instead, never duplicated. An
// append past maxPanes drops the oldest pane.
func trailAfterClick(t trail, idx int, target paneAddr) trail {
	for i, p := range t.Panes {
		if p == target {
			return trail{Panes: t.Panes, Focus: i, Reader: -1, Meta: -1}
		}
	}
	panes, focus := capPanes(append(slices.Clone(t.Panes[:idx+1]), target))
	return trail{Panes: panes, Focus: focus, Reader: -1, Meta: -1}
}

// capPanes drops the oldest panes past the depth cap and returns the index
// of the last pane — the focus every append lands on.
func capPanes(panes []paneAddr) (kept []paneAddr, last int) {
	if len(panes) > maxPanes {
		panes = panes[len(panes)-maxPanes:]
	}
	return panes, len(panes) - 1
}

// trailAskAbout opens the librarian beside pane idx: panes right of it drop
// (the click algebra), a librarian already on the trail moves here rather
// than duplicating — the conversation is server-side, so nothing is lost —
// and it takes focus.
func trailAskAbout(t trail, idx int) trail {
	panes := slices.DeleteFunc(slices.Clone(t.Panes[:idx+1]), func(p paneAddr) bool { return p.Kind == paneLibrarian })
	panes, focus := capPanes(append(panes, paneAddr{Kind: paneLibrarian}))
	return trail{Panes: panes, Focus: focus, Reader: -1, Meta: -1}
}

// trailLayout opens targets as panes right of pane idx, skipping any already
// on the path up to it; focus lands on the first new pane so pane idx stays
// expanded beside it. Nothing new to open yields an empty trail.
func trailLayout(t trail, idx int, targets []paneAddr) trail {
	panes := slices.Clone(t.Panes[:idx+1])
	for _, target := range targets {
		if len(panes) == idx+maxPanes {
			break // fewer new panes than the cap keeps pane idx after the drop
		}
		if !slices.Contains(panes, target) {
			panes = append(panes, target)
		}
	}
	if len(panes) == idx+1 {
		return trail{}
	}
	focus := idx + 1
	if drop := len(panes) - maxPanes; drop > 0 {
		panes, focus = panes[drop:], focus-drop
	}
	return trail{Panes: panes, Focus: focus, Reader: -1, Meta: -1}
}

// trailFocused is the spine/header click: same path, attention moves.
func trailFocused(t trail, idx int) trail {
	return trail{Panes: t.Panes, Focus: idx, Reader: -1, Meta: -1}
}

// paneMode is how pane idx renders: the focus in full, one neighbour's body
// beside it, every other pane a spine. The neighbour is the left one; pane
// zero has none, so its right neighbour opens instead of leaving half the room bare.
func paneMode(t trail, idx int) string {
	switch {
	case idx == t.Focus:
		return "focused"
	case idx == t.Focus-1, t.Focus == 0 && idx == 1:
		return "body"
	}
	return "spine"
}

// homeTrail is where the room opens: the universe floor in focus, with the
// librarian beside it when one is on duty.
func homeTrail(librarian bool) trail {
	panes := []paneAddr{{Kind: paneFloor}}
	if librarian {
		panes = append(panes, paneAddr{Kind: paneLibrarian})
	}
	return trail{Panes: panes, Focus: 0, Reader: -1, Meta: -1}
}

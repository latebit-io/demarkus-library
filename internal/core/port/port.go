// Package port declares the hexagon's boundaries: the interfaces the core
// offers (inbound / driving) and the interfaces the core needs (outbound /
// driven). Adapters depend on these; the core never depends on adapters.
package port

import (
	"context"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The web adapter composes its inbound ports as ReadingService. Narrower
// consumers take just the operations they use. The librarian and palette
// use Catalog separately for unrendered catalog reads.
//
// Every context-taking method takes the request context (cancellation + the
// logged-in reader's bearer in broker mode, Phase 1b/ADR 0004) and a world: the
// library spans a universe of worlds, and a document's address is (world, path).
// A world is either a knowledge-system world name (resolved by the broker) or a
// demarkus host[:port] reached directly — the distributed knowledge graph is
// traversable across both.

// Reader is the read side: fetch and render documents, listings, editions, and
// the catalog, plus the trail engine's cached variants.
type Reader interface {
	// Read fetches and renders the document at (world, path).
	Read(ctx context.Context, world, path string) (domain.Document, error)
	// Browse renders a directory listing (the stacks) at (world, path).
	Browse(ctx context.Context, world, path string) (domain.Document, error)
	// Open reads (world, path), dispatching to Browse for a listing path and
	// Read for a document (domain.IsListingPath) — so callers address a
	// resource without re-deciding the listing-vs-document rule themselves.
	Open(ctx context.Context, world, path string) (domain.Document, error)
	// History renders the edition history of the document at (world, path).
	History(ctx context.Context, world, path string) (domain.Document, error)
	// Search renders the card catalog (LOOKUP) results for query under scope
	// in world.
	Search(ctx context.Context, world, scope, query string) (domain.Document, error)
	// Tag renders the card catalog filtered to one tag — the lookup-backed
	// tag page that replaces the global search box (ADR 0005 decision 5).
	Tag(ctx context.Context, world, tag string) (domain.Document, error)
	// Raw returns the unrendered source of the document at (world, path) —
	// the projection's escape to protocol (ADR 0005 decision 12).
	Raw(ctx context.Context, world, path string) (domain.RawDocument, error)
	// NameIndex returns the name index (ADR 0006 §3): the catalog entries of
	// world, or of every authorized world when world is "", in the catalog's
	// rank order. A partial universe answer comes with a PartialLookupError.
	NameIndex(ctx context.Context, world string) ([]domain.IndexEntry, error)
	// NameIndexCached is NameIndex served within a TTL and dropped by a
	// write: the palette's read on every keystroke, and the unfocused
	// listing panes' (ADR 0009). A partial universe answer stands briefly.
	NameIndexCached(ctx context.Context, world string) ([]domain.IndexEntry, error)

	// ReadCached, BrowseCached, OpenCached, and TagCached are the trail
	// engine's unfocused-pane reads (ADR 0005 decision 9): served from the
	// rendered-document cache, reading through on a miss. The focused pane
	// uses the live methods, which refresh the cache — so a trail click
	// costs exactly one world read. Without a cache wired they behave as
	// their live counterparts. OpenCached dispatches by path shape like Open.
	ReadCached(ctx context.Context, world, path string) (domain.Document, error)
	BrowseCached(ctx context.Context, world, path string) (domain.Document, error)
	OpenCached(ctx context.Context, world, path string) (domain.Document, error)
	TagCached(ctx context.Context, world, tag string) (domain.Document, error)
}

// GraphService is the render-time observed-links graph (R3; ADR 0005 §16): the
// web adapter records resolved links, the core owns the edge store and answers
// backlink / neighborhood queries.
type GraphService interface {
	// RecordLinks records the in-universe document links observed in the
	// rendered document at (world, path), replacing any prior observation. The
	// web adapter calls this after resolving links (rewriteLinks owns the URL
	// scheme); the core owns the edge store. This is the render-time
	// observed-links map that feeds Backlinks and Neighborhood —
	// transport-symmetric, no broker graph store required.
	RecordLinks(world, path string, targets []domain.Ref)
	// Backlinks returns the documents linking to (world, path) — the margin's
	// "referenced by" block. Best-effort: empty when none is known, never an error.
	Backlinks(ctx context.Context, world, path string) []domain.Ref
	// Neighborhood is the graph pane's data (ADR 0005 decision 4): the document
	// plus its outbound and inbound edges, observed map unioned with the hub's
	// reference edges; ctx carries the reader for the hub read. Never an error.
	Neighborhood(ctx context.Context, world, path string) domain.Neighborhood
}

// MapService assembles the spatial views (ADR 0005 decision 4): the universe
// floor and one-world map, each with a live build and a cached variant for
// unfocused panes (the focused-live policy every pane follows).
type MapService interface {
	// Floor assembles the universe view's data: the authorized worlds and each
	// world's top-importance catalog entries. Live rebuild; FloorCached serves
	// the last build when the floor pane is unfocused.
	Floor(ctx context.Context) (domain.Floor, error)
	FloorCached(ctx context.Context) (domain.Floor, error)
	// WorldMap assembles the world-view zoom (the floor one zoom in): one
	// world's catalog grouped into directory clusters with the intra-world
	// edges among the rendered documents. Live rebuild; WorldMapCached serves
	// the last build for an unfocused/parent pane.
	WorldMap(ctx context.Context, world string) (domain.WorldMap, error)
	WorldMapCached(ctx context.Context, world string) (domain.WorldMap, error)
	// WorldNames lists the worlds this reader may open, sorted. It shares the
	// floor's cached world list, so it costs one small read at most.
	WorldNames(ctx context.Context) ([]string, error)
}

// Catalog is the unrendered catalog the librarian reads: ranked LOOKUP hits and
// edition lists as data, where Reader's Search and History render pages.
type Catalog interface {
	// Lookup searches one world's catalog, or every readable world when
	// q.World is empty. A partial universe answer returns its hits together
	// with a *domain.PartialLookupError.
	Lookup(ctx context.Context, q domain.CatalogQuery) (domain.CatalogResult, error)
	// Versions returns the edition list of the document at (world, path) as
	// the world's markdown.
	Versions(ctx context.Context, world, path string) (domain.RawDocument, error)
}

// Editor is the cataloging desk's write side (Phase 3).
type Editor interface {
	// EditDraft fetches the source view for the edit form: the document's raw
	// markdown plus its current metadata and version, so the editor pre-fills
	// exactly what the catalog holds.
	EditDraft(ctx context.Context, world, path string) (domain.EditDraft, error)
	// Preview renders edit-buffer markdown to sanitized HTML for the desk's
	// live preview — the same renderer the reader uses, so what you see is what
	// publishes. No fetch, no write.
	Preview(markdown string) (domain.Rendered, error)
	// Publish writes the document, then re-reads it live so the room shows
	// fresh content (focused-live). A stale non-zero ExpectedVersion returns a
	// *domain.MergeCandidate instead, with nothing committed.
	Publish(ctx context.Context, req domain.PublishRequest) (domain.Document, *domain.MergeCandidate, error)
	// MergeFields merges req's metadata with the edition at newerVersion, so
	// saving a candidate does not undo another editor's changes unseen.
	MergeFields(ctx context.Context, req domain.PublishRequest, newerVersion int) (domain.MetaFields, error)
	// Append adds body to the end of the document at (world, path) and returns
	// the re-read result (focused-live). The lightweight "add to" — metadata is
	// preserved, the version auto-resolves.
	Append(ctx context.Context, world, path, body string) (domain.Document, error)
}

// ContributorReader checks retained editions only on request. Progress reports
// how many of the available editions have been examined so far.
type ContributorReader interface {
	Contributors(ctx context.Context, ref domain.Ref, through int, progress func(int, int)) (domain.Contributions, error)
}

// ReadingService is the full inbound surface the web adapter drives.
type ReadingService interface {
	Reader
	ContributorReader
	GraphService
	MapService
	Editor
}

// DocumentWatcher signals that one document, or anything under a listing
// path, may have changed: each receive means "re-read it". A hint only, never
// content; the channel closes when ctx ends.
type DocumentWatcher interface {
	WatchDocument(ctx context.Context, world, path string) <-chan struct{}
}

// Pulse lists the latest writes in worlds the reader may see, newest first.
// Each recorded write signals that the list may have changed.
type Pulse interface {
	Pulse(ctx context.Context) ([]domain.Pulse, error)
	WatchPulse(ctx context.Context) <-chan struct{}
}

// Presence lists who used the knowledge system lately, the reader included:
// best effort, in a stable order. domain.ErrPresenceUnsupported means the
// system keeps no such list.
type Presence interface {
	Present(ctx context.Context) ([]domain.Presence, error)
}

// LiveService is everything the room's live streams read from the change feed.
type LiveService interface {
	DocumentWatcher
	Pulse
}

// WorldGateway is an outbound (driven) port — read from demarkus worlds. The
// adapter translates transport status into domain errors and returns markdown
// bodies for the core to render. Implementations: direct QUIC (world is a
// host), the broker MCP gateway (world is a knowledge-system name, bearer
// from ctx), and the federated composite that routes between them by the
// world identifier's shape.
type WorldGateway interface {
	Fetch(ctx context.Context, world, path string) (domain.RawDocument, error)
	List(ctx context.Context, world, path string) (domain.RawDocument, error)
	Versions(ctx context.Context, world, path string) (domain.RawDocument, error)
	// Lookup queries one world's catalog. The match-all query "*" works only
	// on servers ≥ the match-all release; older servers reject it.
	Lookup(ctx context.Context, world string, q domain.LookupQuery) (domain.RawDocument, error)
	// LookupAll queries every readable world under the same server-relative
	// scope. Result paths are qualified mark:// URLs in broker mode.
	LookupAll(ctx context.Context, q domain.LookupQuery) (domain.RawDocument, error)
	// Worlds enumerates the universe this gateway can reach: the broker's
	// mark_worlds (authorization-filtered) or the single home world over
	// QUIC. The non-brokered universe is extensional — one world — so an
	// empty or single-element answer is correct there, not degraded.
	Worlds(ctx context.Context) ([]domain.WorldInfo, error)

	// Publish writes the document over mark_publish (Phase 3). Metadata travels
	// out of band, never as a body fence (ADR 0005 decision 11). Gateways with
	// no write path (direct QUIC) return domain.ErrWriteUnsupported.
	Publish(ctx context.Context, req domain.PublishRequest) (domain.PublishResult, error)

	// Append concatenates body onto the end of the document at (world, path) —
	// the cataloging desk's lightweight "add to" (Phase 3), over mark_append.
	// Additive and metadata-preserving (the server auto-resolves the version),
	// so it carries no PublishMeta. Returns the new version; gateways with no
	// write path return domain.ErrWriteUnsupported.
	Append(ctx context.Context, world, path, body string) (int, error)
}

// Renderer is an outbound (driven) port — markdown to sanitized HTML plus
// the properties parsed from a leading frontmatter fence.
type Renderer interface {
	Render(markdown string) (domain.Rendered, error)
}

// DocumentCache is an outbound (driven) port — the rendered-document cache
// the trail engine requires (ADR 0005 decision 9), keyed by the service's
// addresses. Focused-live reads and change hints (Evict) bound staleness.
type DocumentCache interface {
	Get(key CacheKey) (domain.Document, bool)
	Put(key CacheKey, doc domain.Document)
	// Evict drops every entry whose key match reports true.
	Evict(match func(key CacheKey) bool)
}

// CacheKey addresses one cached render. Reader is part of it: the cache is
// shared by every session on the pod, and one reader's render must never
// serve a reader who cannot read it.
type CacheKey struct {
	Kind, Reader, World, Name string
}

// ChangeFeed is an outbound (driven) port — change hints from watched worlds
// (demarkus WATCH). The channel closes when ctx ends.
type ChangeFeed interface {
	Changes(ctx context.Context) <-chan domain.Change
	// Follows reports whether a watch on the world is open. One riding out a
	// lost connection counts, so a caller still bounds what it keeps.
	Follows(world string) bool
}

// GraphExportParser is an outbound (driven) port — decode a hub's published
// /graph.md body into domain graph terms: mark:// endpoints only, hosts
// lowercased, one reference edge per document pair. The export format is
// owned by the demarkus client and stays behind this seam.
type GraphExportParser interface {
	ParseGraphExport(body string) ([]domain.GraphNode, []domain.Edge)
}

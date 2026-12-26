// Package domain holds the reading-room entities and errors. It is the center
// of the hexagon: it depends on nothing else in the project (no Echo, no
// demarkus client, no html/template).
package domain

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNotFound means a world has no document at the requested path (demarkus
// status not-found).
var ErrNotFound = errors.New("document not found")

// ErrArchived means the world holds the document but has retired it: named in
// listings, refused on read. Wraps ErrNotFound so absence checks keep working,
// while the read path can tell a retired document from a broken link.
var ErrArchived error = archivedError{}

type archivedError struct{}

func (archivedError) Error() string { return "document is archived" }
func (archivedError) Unwrap() error { return ErrNotFound }

// ErrUnauthorized means a world rejected the read (status unauthorized or
// not-permitted). Phase 1 turns this into an OAuth challenge.
var ErrUnauthorized = errors.New("not authorized to read document")

// ErrConflict means a write's expected_version no longer matches the world's
// current version — the document changed since the editor opened it (Phase 3
// cataloging desk). The reader reloads and reapplies rather than overwriting.
var ErrConflict = errors.New("document changed since it was opened")

// ErrWriteUnsupported means the gateway has no write path for this world — a
// direct QUIC world reached without a write token (Phase 3). Broker-mode worlds
// write through mark_publish; this keeps the read-only degradation honest.
var ErrWriteUnsupported = errors.New("writing not supported for this world")

// ErrOutcomeUnknown means the write may have landed.
var ErrOutcomeUnknown = errors.New("write outcome unknown")

// RefusedError is a write the world rejected, with its reason.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "write refused: " + e.Reason }

// PartialLookupError carries usable cross-world matches while preventing failed
// worlds from being mistaken for authoritative absence.
type PartialLookupError struct {
	Failed       int
	Worlds       int
	FailedWorlds []string
}

func (e *PartialLookupError) Error() string {
	message := fmt.Sprintf("lookup incomplete: %d of %d worlds failed", e.Failed, e.Worlds)
	if len(e.FailedWorlds) > 0 {
		message += " (" + strings.Join(e.FailedWorlds, ", ") + ")"
	}
	return message
}

// MergeCandidate is the broker's answer to an edit whose expected_version is
// stale (on_conflict="merge"): the document changed underneath the editor, so
// the broker three-way-merges the editor's body against the current version and
// returns the result for the human to review rather than failing the write.
// Body is the merged markdown — with git-style <<<<<<< / ======= / >>>>>>>
// markers where both sides edited the same lines (HasMarkers). PublishAtVersion
// is the expected_version to resolve at: re-publishing the reviewed body with it
// commits the merge.
type MergeCandidate struct {
	Body             string
	PublishAtVersion int
	HasMarkers       bool
	Fields           MetaFields
}

// MetaFields are the metadata controls of the edit form.
type MetaFields struct {
	Title      string
	Tags       []string // ordinary tags, status: axis removed
	Importance string
	Status     string
}

// PublishResult is a write's outcome: a committed Version, or a Merge candidate
// when the write hit a stale version and the broker merged instead of failing
// (Merge non-nil ⇒ nothing was committed; the caller reviews and re-publishes).
type PublishResult struct {
	Version int
	Merge   *MergeCandidate
}

// PublishMeta is the out-of-band metadata a write carries (ADR 0005 decision
// 11; the demarkus metadata channel). It maps to mark_publish's metadata object
// — never a body frontmatter fence. Status rides Tags as the status: axis, so
// it is not a separate field here. Importance is the raw 0–1 string so the
// editor round-trips what the catalog holds; an empty field clears it.
type PublishMeta struct {
	Title      string
	Tags       []string
	Importance string
}

// PublishRequest is one write. ExpectedVersion 0 creates (a path-taken
// conflict is ErrConflict); a stale non-zero version yields a MergeCandidate
// instead of committing.
type PublishRequest struct {
	World           string
	Path            string
	Body            string
	Meta            PublishMeta
	ExpectedVersion int
}

// LookupQuery is one catalog query, aimed at a world by Lookup or at every
// readable world by LookupAll. Query "*" is the match-all form; Limit <= 0
// lets the server apply its default, so match-all callers pass a cap.
type LookupQuery struct {
	Scope  string
	Query  string
	Filter string // comma-separated key=value predicate; tag pages pass tag=<tag>
	Limit  int
	Match  string // "" matches tags and titles; MatchBody asks for section text
}

// EditDraft is the source view the cataloging desk edits: a document's raw
// markdown body plus its current out-of-band metadata and version, fetched to
// pre-fill the edit form. Version guards the write (expected_version); Status is
// split out of Tags for the form's status picker.
type EditDraft struct {
	Path string
	Body string
	MetaFields
	Version int
}

// RawDocument is a document as fetched from a world, before rendering.
type RawDocument struct {
	Source   string            // world identity, e.g. host:port
	Path     string            // requested path
	Body     string            // raw markdown
	Metadata map[string]string // cataloged metadata (title, tags, importance, ...)
}

// Property is one parsed body-frontmatter key/value, in source order. The
// reading room renders these in the margin's document-properties block
// (ADR 0005 decision 7): the fence is stripped from the body but its content
// is shown friendly, never raw.
type Property struct {
	Key   string
	Value string
}

// Rendered is the renderer's output: sanitized HTML plus the properties
// parsed from the body's leading frontmatter fence, if any.
type Rendered struct {
	HTML       string
	Properties []Property
	// Title is the text of the body's leading H1, lifted out and stripped from
	// HTML so the reading-room pane (which renders the document title itself)
	// does not show it twice. Empty when the body does not start with an H1.
	Title string
	// TitleAnchor is the lifted H1's protocol anchor, so the pane's own <h1>
	// can still be the #fragment target. Empty when nothing was lifted.
	TitleAnchor string
}

// Ref is a knowledge-graph coordinate: a document addressed by (world, path).
// It is comparable, so it serves as a map key in the link graph. Edges are
// observed at render time (rewriteLinks already resolves every link to its
// target world+path), giving backlinks and the graph pane a transport-
// symmetric source with no broker dependency (R3 decision; ADR 0005 §16).
type Ref struct {
	World string
	Path  string
}

// GraphNode is one document node of a hub's published graph export: a Ref
// plus the crawl status the export recorded for it.
type GraphNode struct {
	Ref    Ref
	Status string
}

// Neighborhood is the graph pane's data (ADR 0005 decision 4): one document
// and its observed edges — Out are documents Center links to, In are
// documents that link to Center. Derived from the render-time observed-links
// map, so a never-rendered neighbor is simply absent (honest cold state).
type Neighborhood struct {
	Center Ref
	Out    []Ref
	In     []Ref
}

// Degree is the reference count in both directions: what the graph affordance
// shows, and the test for whether there is a graph worth drawing at all.
func (n Neighborhood) Degree() int { return len(n.Out) + len(n.In) }

// EdgeType classifies a graph edge so each surface can draw only the relation
// it owns (navigation rework, ADR 0006, supersedes ADR 0005 d5/d8). The
// principle: containment is the list/index's job, references are the graph's.
//   - EdgeReference: an in-body mark:// link (or its inverse, a backlink). The
//     graph overlay's primary edge; observed at render time or read from the
//     durable hub /graph.md export.
//   - EdgeContainment: a parent/child path relationship (nib/ → nib/mission.md),
//     derived from the path tree — never a stored link. The index/world map
//     owns this; the graph overlay omits it (or draws a faint structural hint).
//
// Orphan detection (ADR 0006 §0.2) keys off EdgeReference only: a doc is an
// orphan when it has zero reference edges in or out. Containment never counts —
// every doc has a parent dir, so containment would make orphans impossible.
type EdgeType string

// The edge types (ADR 0006 §0.1): a reference is an in-body mark:// link or its
// inverse; containment is a parent/child path relationship derived from the
// path tree. The graph overlay draws references and drops/fades containment.
const (
	EdgeReference   EdgeType = "reference"
	EdgeContainment EdgeType = "containment"
)

// Edge is a typed directed link between two documents in the knowledge graph.
// The floor renders these between world clusters (and to portal nodes); they
// come from the durable hub graph export unioned with the R3 observed-links map.
// Type lets the graph overlay draw references and drop/fade containment without
// recomputing. Rel is the optional declared predicate of a typed relation
// (rel-<predicate> publisher metadata, e.g. "supersedes"); "" for a plain body
// link. Edge stays comparable, so it remains a map key for the dedup sets in
// worldEdges/intraWorldEdges.
type Edge struct {
	From Ref
	To   Ref
	Type EdgeType
	Rel  string
	// Count is how many document edges a rolled-up (world-level) edge stands
	// for; 0 on a document edge. Set after dedup, so it never keys a set.
	Count int
}

// WorldInfo is one world of the universe: a mark_worlds row in broker mode,
// or the home world in single-world QUIC mode. URL is the world's public
// mark:// address and may be empty — Name remains the addressing primitive.
//
// Address is the world's internal dial address (the broker's mark_worlds
// `address` column, a mark://host:port): where the broker routes and the
// federation agent crawls, which is therefore how the topology graph keys this
// world's nodes. The floor uses it to join host-keyed graph edges back to
// Name. Empty for older brokers / QUIC mode, where URL is the join host.
type WorldInfo struct {
	Name    string
	URL     string
	Address string
}

// FloorDoc is one catalogued document rendered on the floor: a world's
// satellite, weighted by catalog importance, badged by status.
//
// Orphan flags a document the durable hub topology knows as a node but that
// participates in zero reference edges, in or out (ADR 0006 §0.2). It is a
// passive signal the index/map can render without recomputing — the one cue the
// containment list can't give. Derived from the hub graph alone, never the
// render-time observed-links map: an unobserved doc has no observed edges and
// would falsely flag, so absent a durable graph nothing is an orphan (this
// keeps ADR 0005 d8's honest cold state — zero observed edges ≠ a defect).
type FloorDoc struct {
	Path       string
	Title      string
	Importance float64
	Status     string
	Orphan     bool
}

// FloorWorld is one world's cluster on the floor: its identity, its
// top-importance documents, and whether the catalog read failed (an
// unreachable world still renders — dimmed, satellite-less — rather than
// hiding; absence would read as nonexistence).
//
// Portal marks a world that is not in the authorized set but appears as the
// far end of an observed/hub edge — an externally-linked host, the extensional
// universe made visible (ADR 0005 §16, plans addendum). A portal renders as a
// small rim node with no satellites.
type FloorWorld struct {
	World WorldInfo
	Docs  []FloorDoc
	CatalogSize
	Err    bool
	Portal bool
}

// WorldCluster is one top-level directory of a world's catalog on the world
// map (zoom level 2; plans §"Universe-view research"). Dir is the first path
// segment (the heading "plans/"); Docs are the top-importance documents drawn
// as labeled nodes; More is how many further docs the dir holds beyond Docs —
// rendered as a "+N more" aggregate bubble that links to ListPath (the dir's
// listing pane, the stacks). Dir "" collects the world-root documents.
type WorldCluster struct {
	Dir      string
	Docs     []FloorDoc
	More     int
	ListPath string
}

// WorldMap is one world's catalog zoomed in (ADR 0005 decision 4 — the floor
// at one zoom in): its documents grouped into directory clusters, plus the
// intra-world edges among the rendered (labeled) documents. Derived from the
// same MCP-readable channel the floor uses (mark_lookup "*"), so the projection
// adds layout, never information.
type WorldMap struct {
	World    WorldInfo
	Clusters []WorldCluster
	Edges    []Edge
	CatalogSize
	// Unreadable marks a map whose catalog read failed (an old/unreachable
	// world, a rejected query): the view renders a notice instead of 502'ing,
	// mirroring the floor tombstoning a single unreadable world.
	Unreadable bool
}

// Floor is the universe view's data: every visible world cluster plus the
// edges between them (ADR 0005 decision 4 — the floor is pane zero). Derived
// entirely from MCP-readable channels (decision 11): mark_worlds + per-world
// catalog lookups for nodes, the hub graph export ∪ the observed-links map for
// edges. Edges are world-level: a link from any doc in From to any doc in To.
type Floor struct {
	Worlds []FloorWorld
	Edges  []Edge
}

// IndexEntry is one row of the name index (ADR 0006 §3), in the catalog's
// rank order: what RankIndex matches (title, tags, world and path) for a
// known-item jump. Status badges the row.
type IndexEntry struct {
	Title  string
	Path   string
	World  string
	Status string
	Tags   []string // the catalog's declared tags, status axis included
	Orphan bool     // zero reference edges (ADR 0006 §0.2); set for one world's index only
}

// Document is a rendered, display-ready document. HTML is already sanitized; the
// inbound web adapter is responsible for marking it safe for its template.
//
// The margin fields carry the trust signals of ADR 0005 decisions 6–8: Status
// resolved by authority order (metadata status: tag axis, then frontmatter,
// absent ⇒ draft), Tags from catalog metadata, provenance
// (Modified/Version/Agent) from response metadata, Properties from parsed
// frontmatter. Listings and catalog views leave them zero — an empty margin
// is correct.
type Document struct {
	Title       string
	TitleAnchor string // the lifted H1's anchor (see Rendered.TitleAnchor)
	Source      string
	Path        string
	HTML        string

	Status     string // status vocabulary: draft | wip | accepted | archived
	Type       string // OKF document kind (the OKF-native `type` field); empty ⇒ untyped
	Tags       []string
	Properties []Property // parsed body frontmatter
	Modified   string
	Version    string // the edition; a listing's is a digest of what it lists
	Agent      string // the writing software
	User       string // the verified person, when the surface stamped one
	// Meta is every out-of-band catalog metadata entry not already surfaced in a
	// dedicated slot (Type/Tags/Modified/Version/Agent/User/Status/Title), sorted by
	// key — importance, etag, content-hash, and any publisher-custom keys. The
	// margin renders it whole so no cataloged metadata is hidden.
	Meta []Property
}

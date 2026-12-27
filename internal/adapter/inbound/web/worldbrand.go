package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
	"gopkg.in/yaml.v3"
)

// In-world branding (ADR 0008): a world brands itself through markdown
// documents under WorldBrandDir. branding.md is the anchor, so an unbranded
// world costs one read per TTL and never touches the others. The hub world's
// documents also brand the room as a whole (name, logo, favicon, stylesheet).
const (
	WorldBrandDir     = "/.well-known/library/"
	WorldBrandDoc     = WorldBrandDir + "branding.md"
	WorldBrandCSS     = WorldBrandDir + "site.css.md"
	WorldBrandLogo    = WorldBrandDir + "logo.md"
	WorldBrandFavicon = WorldBrandDir + "favicon.md"

	worldBrandMaxBytes = 256 << 10
)

const (
	// worldBrandTTL is how long a brand is served without word of changes.
	worldBrandTTL = time.Minute
	// worldBrandFollowedTTL applies while the world's changes are followed,
	// since a hint expires its brand at once; it bounds what a missed one costs.
	worldBrandFollowedTTL = 15 * time.Minute
	// worldBrandSettle is how long after a change a load may still answer from
	// before it: the broker's public branding route caches for a minute. Such
	// a brand keeps the short TTL.
	worldBrandSettle = 2 * worldBrandTTL
)

// rawReader is the slice of the reading port this resolver needs: branding
// documents are read as source, never rendered.
type rawReader interface {
	Raw(ctx context.Context, world, path string) (domain.RawDocument, error)
}

// brandingFile is the yaml fence of branding.md. Unknown keys are ignored so
// a newer world does not break an older library.
type brandingFile struct {
	Name      string            `yaml:"name"`
	Theme     map[string]string `yaml:"theme,omitempty"`
	Librarian *brandLibrarian   `yaml:"librarian,omitempty"`
}

// brandLibrarian is how a hub world presents the room's librarian: the name
// it answers to and house instructions for its voice and focus.
type brandLibrarian struct {
	Name         string `yaml:"name,omitempty"`
	Instructions string `yaml:"instructions,omitempty"`
}

// worldAsset is one unwrapped asset, ready to serve.
type worldAsset struct {
	ctype string
	blob  []byte
}

// worldBrand is a world's resolved identity; the zero value means the world
// declares none, which is cached too so absence stays cheap.
type worldBrand struct {
	name    string
	tokens  map[string]string
	rawCSS  string      // the stylesheet as published, for the desk
	sheet   *worldAsset // tokens + rawCSS, ready to serve; nil ⇒ none
	logo    *worldAsset
	favicon *worldAsset // read for the hub only: the favicon link lives in the head
	// librarian is honored for the hub only: the librarian serves the room.
	librarian brandLibrarian

	loaded   time.Time // zero ⇒ expired
	settled  bool      // loaded well after any change, so it may outlive worldBrandTTL
	fallback bool      // the last good brand, kept because a later load failed
}

// empty reports whether the world brands its pages; a librarian block alone
// does not, since it names no page identity.
func (b worldBrand) empty() bool {
	return b.name == "" && b.sheet == nil && b.logo == nil && b.favicon == nil
}

// unbranded reports whether the world's documents declare nothing at all.
func (b worldBrand) unbranded() bool {
	return b.empty() && b.librarian == (brandLibrarian{})
}

// brandDesk is what the branding desk pre-fills from a world's documents.
type brandDesk struct {
	Name       string
	Tokens     map[string]string
	CSS        string
	LogoURL    string
	FaviconURL string
	Librarian  brandLibrarian
}

// WorldBrands resolves and caches in-world branding per world. Reads carry
// the requesting reader's identity; a resolved brand is then shared for the
// TTL, which is fine because branding is not confidential.
type WorldBrands struct {
	source rawReader
	hub    string // the world whose documents brand the room; "" ⇒ none
	// hubSource reads the hub without a bearer (the broker's public branding
	// route); nil, or a 404 on the anchor, means an older broker: use source.
	hubSource rawReader
	follows   func(world string) bool // nil ⇒ no world's changes are followed
	now       func() time.Time

	mu      sync.Mutex
	byWorld map[string]worldBrand
	loads   map[brandKey]*brandLoad // in flight
	changes map[string]brandChange  // by domain.WorldKey, as hints and requests spell worlds apart
	swept   time.Time               // last sweep
}

// brandChange counts a world's invalidations, so a load across one stores its
// result expired, and dates the last one; see worldBrandSettle.
type brandChange struct {
	gen uint64
	at  time.Time
}

// brandKey is what requests must agree on to share a load: the reader, since
// one may be refused what another may read, and the world's invalidations so
// far, so a request after a change never joins a load from before it.
type brandKey struct {
	world, reader string
	gen           uint64
}

// brandLoad is one load, shared by the requests that wait on done.
type brandLoad struct {
	done      chan struct{}
	brand     worldBrand
	abandoned bool // the loading request ended first, so the result says nothing
}

// NewWorldBrands builds the resolver over a source of raw documents.
func NewWorldBrands(source rawReader) *WorldBrands {
	return &WorldBrands{source: source, now: time.Now, byWorld: map[string]worldBrand{}, loads: map[brandKey]*brandLoad{}, changes: map[string]brandChange{}}
}

// WithHub names the world whose branding documents apply to the whole room:
// every page's name, logo, favicon, and stylesheet, the login page included.
func (w *WorldBrands) WithHub(hub string) *WorldBrands {
	w.hub = strings.TrimSpace(hub)
	return w
}

// WithHubSource reads the hub's documents through a bearer-less source first,
// so a cold pod and the sign-in page resolve the room before anyone signs in.
func (w *WorldBrands) WithHubSource(source rawReader) *WorldBrands {
	w.hubSource = source
	return w
}

// WithChangeHints says ApplyChange hears of changes in the worlds follows
// reports, so their brands can be kept for longer.
func (w *WorldBrands) WithChangeHints(follows func(world string) bool) *WorldBrands {
	w.follows = follows
	return w
}

// Hub is the room-branding world, or "".
func (w *WorldBrands) Hub() string {
	if w == nil {
		return ""
	}
	return w.hub
}

// For returns the world's identity as URLs the templates can use; ok is false
// when the world declares no branding of its own.
func (w *WorldBrands) For(ctx context.Context, world string) (WorldBranding, bool) {
	return brandURLs(world, w.get(ctx, world))
}

// Cached is For without a read: the brand last resolved for the world, fresh
// or stale, for a caller out of time to wait on one.
func (w *WorldBrands) Cached(world string) (WorldBranding, bool) {
	if w == nil {
		return WorldBranding{}, false
	}
	w.mu.Lock()
	brand := w.byWorld[world]
	w.mu.Unlock()
	return brandURLs(world, brand)
}

// brandURLs turns a resolved brand into the URLs templates use; ok is false
// when it declares nothing.
func brandURLs(world string, brand worldBrand) (WorldBranding, bool) {
	if brand.empty() {
		return WorldBranding{}, false
	}
	resolved := WorldBranding{Name: brand.name, Accent: strings.TrimSpace(brand.tokens["accent"])}
	if brand.logo != nil {
		resolved.LogoURL = themeWorldsPrefix + world + "/logo"
	}
	if brand.sheet != nil {
		resolved.CSSURL = themeWorldsPrefix + world + "/site.css"
	}
	if brand.favicon != nil {
		resolved.FaviconURL = themeWorldsPrefix + world + "/favicon"
	}
	return resolved, true
}

// Room returns the identity the hub world declares for the whole room; ok is
// false without a hub or when the hub declares nothing.
func (w *WorldBrands) Room(ctx context.Context) (WorldBranding, bool) {
	if w == nil || w.hub == "" {
		return WorldBranding{}, false
	}
	return w.For(ctx, w.hub)
}

// RoomLibrarian returns the librarian identity the hub world declares; the
// zero value without a hub or when the hub is silent.
func (w *WorldBrands) RoomLibrarian(ctx context.Context) brandLibrarian {
	if w == nil || w.hub == "" {
		return brandLibrarian{}
	}
	return w.get(ctx, w.hub).librarian
}

// Asset returns the bytes behind /theme/worlds/<world>/<file>.
func (w *WorldBrands) Asset(ctx context.Context, world, file string) (worldAsset, bool) {
	brand := w.get(ctx, world)
	var asset *worldAsset
	switch file {
	case "logo":
		asset = brand.logo
	case "site.css":
		asset = brand.sheet
	case "favicon":
		asset = brand.favicon
	}
	if asset == nil {
		return worldAsset{}, false
	}
	return *asset, true
}

// Desk returns the world's stored branding as the desk's form fields, read
// anew: a save writes them back whole, so stale ones would undo a publish.
func (w *WorldBrands) Desk(ctx context.Context, world string) brandDesk {
	w.mu.Lock()
	w.expire(domain.WorldKey(world))
	w.mu.Unlock()
	brand := w.get(ctx, world)
	desk := brandDesk{Name: brand.name, Tokens: brand.tokens, CSS: brand.rawCSS, Librarian: brand.librarian}
	if brand.logo != nil {
		desk.LogoURL = themeWorldsPrefix + world + "/logo"
	}
	if brand.favicon != nil {
		desk.FaviconURL = themeWorldsPrefix + world + "/favicon"
	}
	return desk
}

// Invalidate drops a world's cached brand so the next request re-reads it;
// the branding desk calls it after every successful write.
func (w *WorldBrands) Invalidate(world string) {
	w.mu.Lock()
	delete(w.byWorld, world)
	w.markChanged(domain.WorldKey(world))
	w.mu.Unlock()
}

// markChanged records an invalidation; w.mu is held.
func (w *WorldBrands) markChanged(key string) {
	now := w.now()
	w.sweep(now)
	w.changes[key] = brandChange{gen: w.changes[key].gen + 1, at: now}
}

// ApplyChange expires the world's cached brand when a change touches a
// branding document, or a resync may have. Expired, not dropped, so a failed
// reload still falls back to the last good brand.
func (w *WorldBrands) ApplyChange(change domain.Change) {
	if !change.Resync && !strings.HasPrefix(change.Path, WorldBrandDir) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	key := domain.WorldKey(change.World)
	w.expire(key)
	w.markChanged(key)
}

// expire makes the next request reload the world's brand, which stays as the
// fallback of a failed load; w.mu is held.
func (w *WorldBrands) expire(key string) {
	for world := range w.byWorld {
		if domain.WorldKey(world) != key {
			continue
		}
		brand := w.byWorld[world]
		brand.loaded = time.Time{}
		w.byWorld[world] = brand
	}
}

// get returns the world's brand, loading it when it expired. A page asks for
// its brand, sheet, logo and favicon at once, so one reader's requests share a
// load. The loading request waits it out, a waiting one no longer than its ctx.
func (w *WorldBrands) get(ctx context.Context, world string) worldBrand {
	if w == nil || world == "" {
		return worldBrand{}
	}
	ttl := w.ttl(world)
	abandoned := false // the load this request waited on ran out of its own time
	for {
		w.mu.Lock()
		cached := w.byWorld[world]
		// What that load fell back on is no answer to a request with time left.
		if w.fresh(cached, ttl) && (!abandoned || !cached.fallback) {
			w.mu.Unlock()
			return cached
		}
		key := brandKey{world: world, reader: port.ReaderKey(ctx), gen: w.changes[domain.WorldKey(world)].gen}
		load, waiting := w.loads[key]
		if !waiting {
			load = &brandLoad{done: make(chan struct{})}
			w.loads[key] = load
		}
		w.mu.Unlock()
		if !waiting {
			return w.lead(ctx, key, load)
		}
		select {
		case <-load.done:
			if !load.abandoned {
				return load.brand
			}
			abandoned = true
		case <-ctx.Done():
			return cached
		}
	}
}

// ttl is how long a settled brand of the world is served.
func (w *WorldBrands) ttl(world string) time.Duration {
	if w.follows != nil && w.follows(world) {
		return worldBrandFollowedTTL
	}
	return worldBrandTTL
}

// fresh reports whether the brand can be served without a load; ttl is the
// world's now, so a feed going down shortens what was cached while it ran.
func (w *WorldBrands) fresh(brand worldBrand, ttl time.Duration) bool {
	if !brand.settled {
		ttl = worldBrandTTL
	}
	return !brand.loaded.IsZero() && w.now().Sub(brand.loaded) < ttl
}

// lead runs a load for its own request and those waiting on it.
func (w *WorldBrands) lead(ctx context.Context, key brandKey, load *brandLoad) worldBrand {
	load.abandoned = true // stands if the load panics
	defer func() {
		w.mu.Lock()
		delete(w.loads, key)
		w.mu.Unlock()
		close(load.done)
	}()
	load.brand, load.abandoned = w.reload(ctx, key)
	return load.brand
}

// reload loads and caches the world's brand; abandoned means the request
// ended before the load did.
func (w *WorldBrands) reload(ctx context.Context, key brandKey) (brand worldBrand, abandoned bool) {
	brand, err := w.load(ctx, key.world)
	abandoned = err != nil && ctx.Err() != nil
	w.mu.Lock()
	defer w.mu.Unlock()
	current, change := w.byWorld[key.world], w.changes[domain.WorldKey(key.world)]
	switch {
	case abandoned && errors.Is(ctx.Err(), context.Canceled):
		// The reader left, which says nothing about the world.
		return current, abandoned
	case (err != nil || change.gen != key.gen) && w.fresh(current, worldBrandTTL):
		// Loaded meanwhile, by a reader with more rights or after the change.
		return current, abandoned
	case err != nil:
		// A failed load keeps the last good brand for a short TTL, so a
		// flapping hub does not lose its identity. With nothing good cached it
		// is no result at all: a refused or half-read brand must not pin the
		// stock room, or a name without its sheet, for a TTL (#90).
		if current.unbranded() {
			return worldBrand{}, abandoned
		}
		brand = current
	}
	now := w.now()
	brand.loaded = now
	brand.settled = err == nil && now.Sub(change.at) >= worldBrandSettle
	brand.fallback = err != nil
	// An invalidation since the load began may postdate what it read: keep
	// the result as the fallback, but expired, so the next request reloads.
	if change.gen != key.gen {
		brand.loaded = time.Time{}
	}
	w.sweep(now)
	w.byWorld[key.world] = brand
	return brand, abandoned
}

// sweep drops expired entries of worlds without branding, and changes too old
// to matter to any brand or load: anyone can ask for any world name. Once a
// minute, since it walks them all under the lock every page takes.
func (w *WorldBrands) sweep(now time.Time) {
	if now.Sub(w.swept) < worldBrandTTL {
		return
	}
	w.swept = now
	for world := range w.byWorld {
		if brand := w.byWorld[world]; brand.unbranded() && !w.fresh(brand, w.ttl(world)) {
			delete(w.byWorld, world)
		}
	}
	loading := map[string]bool{}
	for key := range w.loads {
		loading[domain.WorldKey(key.world)] = true
	}
	for key, change := range w.changes {
		if !loading[key] && now.Sub(change.at) >= worldBrandSettle {
			delete(w.changes, key)
		}
	}
}

// load reads the branding documents. A missing anchor is a real absence; any
// other failure (denied, transport) is returned so the caller can decide.
func (w *WorldBrands) load(ctx context.Context, world string) (worldBrand, error) {
	var brand worldBrand
	src, raw, err := w.anchor(ctx, world)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return brand, nil
		}
		return brand, err
	}
	if f, ok := firstFence(raw.Body); ok && (f.Lang == "yaml" || f.Lang == "yml") {
		var declared brandingFile
		if yaml.Unmarshal([]byte(f.Content), &declared) == nil {
			brand.name = strings.TrimSpace(declared.Name)
			brand.tokens = declared.Theme
			if declared.Librarian != nil && world == w.hub {
				brand.librarian = brandLibrarian{
					Name:         strings.TrimSpace(declared.Librarian.Name),
					Instructions: strings.TrimSpace(declared.Librarian.Instructions),
				}
			}
		}
	}
	// A stylesheet that could reach another origin is dropped whole, like an
	// unsafe token block: the world keeps its name and logo.
	body, err := optional(ctx, src, world, WorldBrandCSS)
	if err != nil {
		return brand, err
	}
	if f, ok := firstFence(body); ok && f.Lang == "css" && checkCSS(f.Content) == nil {
		brand.rawCSS = f.Content
	}
	// Tokens first so the world's own CSS can still override them. Unsafe or
	// unknown tokens drop the block, like any other unreadable branding.
	sheet, err := tokensCSS(brand.tokens)
	if err != nil {
		sheet, brand.tokens = "", nil
	}
	if sheet+brand.rawCSS != "" {
		brand.sheet = &worldAsset{ctype: themeCSSType, blob: []byte(sheet + brand.rawCSS)}
	}
	if body, err = optional(ctx, src, world, WorldBrandLogo); err != nil {
		return brand, err
	} else if body != "" {
		brand.logo = decodeLogo(body)
	}
	if world == w.hub {
		if body, err = optional(ctx, src, world, WorldBrandFavicon); err != nil {
			return brand, err
		} else if body != "" {
			brand.favicon = decodeLogo(body)
		}
	}
	return brand, nil
}

// anchor reads branding.md and picks the source for the rest of the load: the
// hub's public route when it answers, else the reader's bearer (an older
// broker's 404, or a gate refusing the route). Deciding once here keeps a
// public 404 on an optional document a plain absence.
func (w *WorldBrands) anchor(ctx context.Context, world string) (rawReader, domain.RawDocument, error) {
	if world == w.hub && w.hubSource != nil {
		raw, err := w.hubSource.Raw(ctx, world, WorldBrandDoc)
		if !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrUnauthorized) {
			return w.hubSource, raw, err
		}
	}
	raw, err := w.source.Raw(ctx, world, WorldBrandDoc)
	return w.source, raw, err
}

// optional reads an asset document the anchor made possible: absence is an
// empty body, so a world with a name and no logo stays cheap, while any other
// failure surfaces so a transient error cannot cache a half brand.
func optional(ctx context.Context, src rawReader, world, path string) (string, error) {
	raw, err := src.Raw(ctx, world, path)
	switch {
	case err == nil:
		return raw.Body, nil
	case errors.Is(err, domain.ErrNotFound):
		return "", nil
	default:
		return "", err
	}
}

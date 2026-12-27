# demarkus-library

The web front-end ("Universe Library") for a demarkus universe: a server-rendered
Go + htmx reading room over a knowledge system. Renders the library metaphor
demarkus already has (bookshelf server, librarian agent, LOOKUP card catalog,
worlds-as-collections) into a human-facing web app.

Plans and ADRs live in the soul world (source of truth:
`mark://soul.demarkus.io/plans/universe-library.md`).

## The reading room

- **Trail canvas** (`/t/*`) — a fixed-viewport canvas of reading columns, root →
  focus. Each pane scrolls independently. **Details** opens the record for a
  document, including trust signals, backlinks and properties (`?meta=`).
  Share the [trail URL](docs/trail-format.md) to reopen the same set of pages.
- **Navigation** — select a title in **Trail** to revisit a page and keep the
  later pages in reach. Long trails open as a numbered list. Fold the trail
  for more reading space. The library menu holds appearance and account
  controls, plus the main navigation on small screens.
- **From here →** suggests up to two pages beside the trail when space allows.
  Hover or focus a link to preview it. **Related** opens the full selection
  when more choices are available. Following a suggestion starts a new branch
  from the focused page.
- **Reader** — press `r` to focus on one document. **Contents** jumps to a
  section, **Aa** adjusts the text size, line width and appearance, and
  **Document details** opens the catalog record. In a wide window, choose
  **Aa → Two pages** to read across a spread. Turn pages with the arrow
  keys, a trackpad, or **Previous** and **Next** at the foot of the page.
  Links keep Reader open. **Back to trail**, `r` or `Esc` returns to the
  passage you reached. If a menu is open, `Esc` closes it first.
- **Details → Contributors** groups saved editions by person and writing
  agent. Expand a name to see who used which agent, or choose **Timeline**
  to follow edits in either direction. Select an edition to read it.
  The library checks retained editions on demand, up to the one on screen.
  It shows the full `user` value (including email) and `agent` when the world
  supplies them. Missing credits and unreadable editions are shown separately.
- **Activity** — select **Activity** in the top navigation or press `v` to
  open it beside the current pane. With WATCH enabled, the timeline shows the latest
  change per document, up to twelve documents, grouped by UTC day. Filter
  by change type, search the list, or click a person or agent to follow
  their edits. Hover or focus a title to preview the document. The title
  opens the current copy and the edition number opens that revision.
  **Here lately** lists recent visitors when the broker supplies them.
- **Documents** (`/w/:world/d/*`) — goldmark-rendered, bluemonday-sanitized
  markdown with syntax highlighting (chroma), alert callouts, emoji, and
  lazy-loaded mermaid + KaTeX islands. Tag pages, full-text search, edition
  history (`/w/:world/versions/*`), and raw source (`/w/:world/raw/*`).
- **Hover preview cards** — in-app document links load a tiny server fragment on
  `mouseenter` (htmx + CSS anchor positioning, no custom JS) showing title,
  status, and opening line, served from the rendered-document cache.
- **Universe** (`/t/u`) — select a world's name to browse its directory
  or its constellation to open the full-screen world map. **Explore** opens
  sections, linked worlds and a reading list inside the card. Filter by
  title, path or status and preview a document before opening it alongside.
  The list uses up to 200 catalog entries per world. A `+` marks a lower
  bound. **Browse all** opens the complete directory.
- **Maps** — the universe map uses the hub's published topology and falls
  back to `mark_worlds` and observed links. World maps (`/w/:world/u`) and
  document graphs (`/w/:world/g/*`) also have standalone links.
- **Cataloging desk** — create (`/w/:world/new`), edit (`/w/:world/edit/*`),
  and append (`/w/:world/append/*`) with a side-by-side live preview rendered
  by the same pipeline the reader uses. Writes are version-guarded: a stale
  save comes back as a merge candidate to review, never a silent overwrite.
  Agent-facing style rules in
  [docs/authoring-contract.md](docs/authoring-contract.md).
- **AI librarian** (`/a`, shortcut `a`, or **Ask** on a document) streams
  answers beside your reading. The question box shows which document is
  in context. **Reading path** shows the search as it happens. Open it
  full screen during the search or from a previous answer. Calls made
  together share a column. A solid line means the earlier result included
  that document's address. Dashes show the order of the search. When the
  answer settles, select a document to open it. A ring marks citations.
  **Sources** lists every document consulted, with a preview
  on hover or keyboard focus. **Open cited documents** adds the citations
  in reading order, skipping documents already on the path to the librarian.
  A draft follows you when you open a citation beside the conversation.
  You can review the steps, stop an answer, reuse a question or start over.
  The nib agent uses read-only catalog, document, edition and link tools.
  `DEMARKUS_LIBRARIAN_ASKS_PER_HOUR` sets the hourly limit per reader.
  The hub can [name the librarian and set house instructions](docs/theming.md).
  Configure an API-key profile through nib's `llm.json` and key store or set
  `LLM_API_KEY`, `LLM_BASE_URL` and `LLM_MODEL`. Without a provider the
  librarian is off duty.
- **Federation** — `mark://` links to demarkus hosts outside the home
  world/knowledge system resolve as direct, anonymous, tokenless QUIC reads
  (default on; `DEMARKUS_FEDERATION=false` pins readers to home).

## Architecture

Server-rendered Go + [Echo](https://echo.labstack.com) v5 + htmx; no JSON tier,
no SPA. **Hexagonal (ports & adapters)** — dependencies point inward (adapters →
ports → core); the core knows nothing of Echo, QUIC, or goldmark. Echo idioms and
file naming follow `latebit-io/bulwarkauth`.

```text
cmd/demarkus-library/        composition root — config, transport selection, wiring
internal/core/
  domain/                    entities + domain errors (no external deps)
  port/                      inbound + outbound port interfaces
  service/                   application core (the hexagon): reading, editing,
                             trails, floor/graph, caches
internal/adapter/
  inbound/web/               Echo handlers/routes/views/templates (driving adapter)
    session/                 sealed session + pending-login cookies (broker mode)
  librarian/                 nib agent → Librarian port
  outbound/world/            direct demarkus QUIC fetch → WorldGateway port
  outbound/broker/           broker MCP gateway → WorldGateway port
  outbound/federated/        routes mark:// refs: home vs external hosts
  outbound/oauth/            broker OAuth client (code + PKCE, confidential)
  outbound/markdown/         goldmark + bluemonday → Renderer port
  outbound/cache/            in-memory LRU → DocumentCache port
```

### Transports

`DEMARKUS_TRANSPORT` selects the outbound world adapter; core and web handlers
are identical in both modes.

- **`quic`** (default) — one world read directly over the demarkus QUIC fetch
  client, no login. The demo/dev path.
- **`broker`** — reads go through the broker's MCP gateway with the reader's
  bearer; the reading room sits behind the org-login turnstile (OAuth code +
  PKCE as a registered confidential web client, tokens sealed in an HttpOnly
  session cookie, CSRF on every state-changing request). Needs a knowledge
  server at 0.107.0 or later.

### Front-end philosophy

Design for reading first. Go renders the pages and fragments, htmx handles
navigation and forms, and the URL describes the shared trail. The browser
keeps scroll positions and the folded trail in the current tab. Reader
remembers text size, line width and page layout across visits in this browser.

The supported reading experience uses JavaScript. Use it for interactions
that benefit from knowing the reader's screen, focus or place on the page.
Keep ordinary links and forms where they work well. The room serves its
assets locally and loads Mermaid and KaTeX only when a document needs them.

## Run

```sh
go run ./cmd/demarkus-library
# open http://localhost:8080
```

Configuration (environment):

| Var | Default | Meaning |
|---|---|---|
| `PORT` | `8080` | HTTP listen port |
| `DEMARKUS_TRANSPORT` | `quic` | `quic` (direct world) or `broker` (MCP gateway + login) |
| `DEMARKUS_FEDERATION` | `true` | follow `mark://` links to external hosts (anonymous QUIC reads) |
| `DEMARKUS_HUB` | home world (quic) / _(empty)_ | world publishing the universe topology for the floor |
| `DEMARKUS_PANE_SCROLL` | `true` | pane-scroll room (ADR 0007); `false` = legacy page-scroll room |
| `DEMARKUS_WATCH` | `true` | WATCH so writes evict cached views at once and the live edition banner shows: the home world (quic), or each knowledge world over the broker's MCP binding on a signed-in reader's bearer (broker; needs knowledge ≥ 0.83.0) |
| `DEMARKUS_LLM_KEYSTORE` | `true` | let the librarian read nib's on-disk key store; `false` = env-only |
| `DEMARKUS_LIBRARIAN_ASKS_PER_HOUR` | `30` | each reader's librarian questions per rolling hour |
| `DEMARKUS_TLS_CERT` / `DEMARKUS_TLS_KEY` | _(empty)_ | serve HTTPS directly (local dev; the cluster ingress terminates TLS) |
| `DEMARKUS_BRANDING` | _(empty)_ | path to a branding manifest (YAML: name, logo, css, `terms`, per-world `worlds`); the vars below layer over it |
| `DEMARKUS_BRAND` | `demarkus Library` | display name in titles, nav, and the login card |
| `DEMARKUS_LOGO` | _(empty)_ | path to a logo image, shown beside the brand name (served at `/theme/logo`) |
| `DEMARKUS_FAVICON` | _(empty)_ | path to the browser-tab icon (served at `/theme/favicon`; a built-in mark otherwise) |
| `DEMARKUS_THEME_CSS` | _(empty)_ | path to an override stylesheet, loaded after the built-in styles (served at `/theme/site.css`) |
| `DEMARKUS_TERM_UNIVERSE` | `Universe` | display word for the whole-knowledge scope (floor, overlay, dock) |
| `DEMARKUS_TERM_LIBRARIAN` | `Librarian` | display name for the AI librarian (nav, pane, and the name it answers to) |
| `DEMARKUS_STATIC_DIR` | _(empty)_ | directory whose files shadow the embedded `/static/` assets (replace `library.css` without a build) |

Theming: the built-in styles live in one stylesheet
(`internal/adapter/inbound/web/static/library.css`, served at
`/static/library.css`) and route every color and font through CSS custom
properties on `:root` — `--paper`, `--ink`, `--muted`, `--faint` (surfaces),
`--font-prose`, `--font-ui`, `--font-mono` (type), `--ok`, `--warn`,
`--danger`, `--info`, `--accent` (signal colors), `--margin-w`, `--gutter`
(layout). A `DEMARKUS_THEME_CSS` stylesheet that overrides only those tokens
rebrands the whole room (both light and dark via `light-dark()`); it loads
last, so any further rule wins the cascade too.

[docs/theming.md](docs/theming.md) is the full guide — the token reference,
the branding manifest (design tokens, the `terms` vocabulary, per-world
entries), the copyable [example pack](docs/branding-example/), in-world
branding (a world's own `/.well-known/library/` documents and the branding
desk at `/w/<world>/branding`; on the hub world they brand the whole room
without a redeploy), the static overlay, example themes, and
per-deployment instructions (binary/systemd, Docker, and the Helm chart's
`library.branding` ConfigMap wiring).

Direct-QUIC mode (`quic`):

| Var | Default | Meaning |
|---|---|---|
| `DEMARKUS_HOST` | `soul.demarkus.io` | demarkus world host (`host[:port]`) |
| `DEMARKUS_DEFAULT_DOC` | `/index.md` | document served at `/` |
| `DEMARKUS_AUTH` | _(empty)_ | read token for private paths |
| `DEMARKUS_INSECURE` | `true` | skip TLS verification (dev worlds use self-signed certs) |

Broker mode (`broker`) — all of `DEMARKUS_BROKER_URL`, `DEMARKUS_CLIENT_ID`,
`DEMARKUS_CLIENT_SECRET`, `DEMARKUS_REDIRECT_URI`, and `DEMARKUS_WORLD` are
required; startup fails loudly on a missing one.

| Var | Default | Meaning |
|---|---|---|
| `DEMARKUS_BROKER_URL` | — | broker origin, e.g. `https://broker.example.org` |
| `DEMARKUS_BROKER_INTERNAL_URL` | _(empty)_ | in-cluster origin (`http://broker.ns.svc`) for server-side broker calls; see below |
| `DEMARKUS_CLIENT_ID` / `DEMARKUS_CLIENT_SECRET` | — | webClients registry entry |
| `DEMARKUS_REDIRECT_URI` | — | must exactly match a registered redirect URI |
| `DEMARKUS_WORLD` | — | world name for `mark://<world>/<path>` reads |
| `DEMARKUS_SCOPES` | `mark.read` | OAuth scopes (space-separated) |
| `DEMARKUS_SESSION_TTL` | `720h` | absolute session lifetime |
| `DEMARKUS_SESSION_KEY` | — | base64 of 32 bytes sealing the session cookie; every replica needs the same one. Unset mints a per-process key: sessions end at restart |
| `DEMARKUS_FORWARD_READER_IP` | `false` | send the reader's IP (`X-Real-IP`, verbatim) as `X-Forwarded-For` on token exchange, refresh and revoke; only behind a proxy that overwrites `X-Real-IP` |
| `DEMARKUS_COOKIE_SECURE` | `true` | Secure flag on the session, CSRF and color-scheme cookies, in every transport (`false` only for plain-HTTP dev; otherwise the browser drops them) |

`DEMARKUS_BROKER_INTERNAL_URL` sends discovery, token, revocation and MCP
calls for the broker's public hosts (the broker URL host and the advertised
issuer host, exact match) to the internal address, keeping the public `Host`
header. Browsers still use the public authorize endpoint. Origin only: no
path, query, fragment or userinfo. With `https://`, the certificate must be
valid for the internal host name: TLS verifies the dialed host, not the
preserved `Host` header. The internal origin must serve both the
management API and `/mcp`; a broker with a separate MCP listener needs an
in-cluster path router (the ingress's job) in front of it. The chart's
NetworkPolicy opens egress to the internal port; the broker's own policy
must admit the library namespace on it. With `http://`, the client secret and
tokens cross the cluster unencrypted. Rate limiting: these calls carry no
client IP, so a broker with `trustForwardedFor: true` keys them on the library
pod IP, and all readers share one bucket.

Each Library instance gives contributor history a separate budget of four
world requests per second, with a burst of eight. Listing editions and
fetching uncached credits both use this budget. Ordinary document reads
stay independent. If a long history runs out of time, readers can retry
and reuse the credits already verified for their account.

## Deploy

`Dockerfile` + Helm chart at `deploy/helm/demarkus-library`. Sessions ride in
the reader's sealed cookie, so with a shared `library.broker.sessionKey` any
replica serves any reader and updates roll; see the chart's `values.yaml` for
running more than one.

## Docs

- [docs/trail-format.md](docs/trail-format.md) — trail URL format (the shared reading-context object)
- [docs/authoring-contract.md](docs/authoring-contract.md) — how agents write markdown the room renders well
- ADRs and phase plans: soul world (`mark://soul.demarkus.io/plans/universe-library.md` and the ADRs it links)

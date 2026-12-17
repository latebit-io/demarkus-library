// islands.js — reading room interactions and on-demand diagram and math
// rendering. A boosted navigation replaces the page body, so mount the new
// controls and rescan for diagrams and math after htmx swaps.
(function () {
  "use strict";

  var loaded = {}; // src -> Promise
  function loadScript(src) {
    if (!loaded[src]) {
      loaded[src] = new Promise(function (resolve, reject) {
        var s = document.createElement("script");
        s.src = src;
        s.onload = resolve;
        s.onerror = function () {
          s.remove();
          reject(new Error("failed to load " + src));
        };
        document.head.appendChild(s);
      }).catch(function (err) {
        // Drop the rejected promise from the cache so the next scan
        // (htmx swap, reload-less retry) attempts the fetch again
        // instead of being pinned to a transient failure forever.
        delete loaded[src];
        throw err;
      });
    }
    return loaded[src];
  }
  function loadCSS(href) {
    if (!loaded[href]) {
      // Same failure-aware caching as loadScript: resolve only when the
      // stylesheet really loaded, evict on error so a later scan retries
      // (otherwise KaTeX could render unstyled for the whole session
      // after one transient fetch failure).
      loaded[href] = new Promise(function (resolve, reject) {
        var l = document.createElement("link");
        l.rel = "stylesheet";
        l.href = href;
        l.onload = resolve;
        l.onerror = function () {
          l.remove();
          reject(new Error("failed to load " + href));
        };
        document.head.appendChild(l);
      }).catch(function (err) {
        delete loaded[href];
        throw err;
      });
    }
    return loaded[href];
  }

  // --- mermaid -----------------------------------------------------------
  // The color-scheme used at el, read through light-dark() so a theme's
  // `only dark` counts, not just the OS preference (#126).
  function isDarkAt(el) {
    var probe = document.createElement("i");
    probe.style.color = "light-dark(#000, #fff)";
    probe.style.forcedColorAdjust = "none"; // high contrast would repaint it
    el.appendChild(probe);
    var dark = getComputedStyle(probe).color === "rgb(255, 255, 255)";
    probe.remove();
    return dark;
  }

  // A world's stylesheet rides in the swapped body and may still be loading
  // when diagrams pick a theme. The timeout covers a sheet that already failed;
  // the result says whether every sheet settled before it.
  function stylesSettled() {
    var pending = Array.prototype.filter.call(
      document.querySelectorAll('link[rel="stylesheet"]'), function (link) { return !link.sheet; });
    if (!pending.length) return Promise.resolve(true);
    return Promise.race([
      Promise.all(pending.map(function (link) {
        return new Promise(function (done) {
          link.addEventListener("load", done, { once: true });
          link.addEventListener("error", done, { once: true });
        });
      })).then(function () { return true; }),
      new Promise(function (done) { setTimeout(done, 3000, false); }),
    ]);
  }

  // "neutral" is mermaid's greyscale theme: diagrams print in the room's ink.
  function mermaidTheme(el) { return isDarkAt(el) ? "dark" : "neutral"; }

  // One render at a time: mermaid's theme is global, so an overlapping run
  // would draw the rest of another's diagrams in its theme.
  var mermaidTurn = Promise.resolve();
  function renderMermaid(root) {
    if (!root.querySelector("pre > code.language-mermaid")) return;
    mermaidTurn = mermaidTurn.then(function () { return drawMermaid(root); });
  }

  // Swap each ```mermaid block for a <pre class="mermaid"> of its source for
  // mermaid.run(); a block that fails to parse is restored as readable source.
  function drawMermaid(root) {
    var blocks = root.querySelectorAll("pre > code.language-mermaid");
    if (!blocks.length) return;
    return Promise.all([loadScript("/static/vendor/mermaid.min.js"), stylesSettled()]).then(function () {
      var at = blocks[0].parentElement.parentElement || document.body, theme = mermaidTheme(at);
      window.mermaid.initialize({ startOnLoad: false, securityLevel: "strict", theme: theme });
      var targets = [];
      blocks.forEach(function (code) {
        var holder = document.createElement("pre");
        holder.className = "mermaid";
        holder.textContent = code.textContent;
        var orig = code.parentElement;
        orig.replaceWith(holder);
        targets.push({ holder: holder, orig: orig });
      });
      return window.mermaid
        .run({ nodes: targets.map(function (t) { return t.holder; }) })
        .catch(function () { /* a parse failure is handled per holder below */ })
        .then(function () {
          // A diagram that failed to parse degrades back to the readable
          // source block; a rendered one gets its popout button.
          targets.forEach(function (t) {
            if (t.holder.querySelector("svg")) {
              t.holder._source = t.orig; // kept for a re-render on a scheme change
              t.holder.dataset.theme = theme;
              dressDiagram(t.holder);
              if (t.orig._refocus) { // a re-theme took the focused popout button away
                t.orig._refocus = false;
                var pop = t.holder.querySelector("button.diagram-pop");
                if (pop) pop.focus();
              }
            } else t.holder.replaceWith(t.orig);
          });
          // The scheme turned mid-run, while these were not yet drawn.
          if (mermaidTheme(at) !== theme) rethemeDiagrams();
          reflowReader();
        });
    }).catch(function (err) {
      // Library failed to load — blocks stay readable source (the
      // designed degradation); log for debuggability, never throw.
      console.warn("mermaid island unavailable:", err);
    });
  }

  // Diagrams bake their theme into the SVG: render again, from the kept
  // source, each one drawn in the other theme. One in the overlay waits.
  function rethemeDiagrams() {
    var stale = false;
    document.querySelectorAll("pre.mermaid").forEach(function (holder) {
      if (holder._source && holder.querySelector(":scope > svg.diagram") &&
          holder.dataset.theme !== mermaidTheme(holder.parentElement)) {
        holder._source._refocus = holder.contains(document.activeElement);
        holder.replaceWith(holder._source);
        stale = true;
      }
    });
    if (stale) renderMermaid(document.body);
  }
  window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", rethemeDiagrams);

  // --- color scheme switch (scheme.go) -----------------------------------
  // htmx posts the choice for the next full load; the attribute repaints this
  // one. savedScheme is what the cookie holds, pendingScheme a post in flight.
  var savedScheme = document.documentElement.dataset.scheme || "auto", pendingScheme = null;
  function applyScheme(choice) {
    var form = document.querySelector("form.scheme");
    if (form) form.querySelectorAll("button").forEach(function (b) {
      b.setAttribute("aria-pressed", String(b.value === choice));
    });
    if (document.documentElement.dataset.scheme === choice) return;
    document.documentElement.dataset.scheme = choice;
    rethemeDiagrams();
  }
  document.addEventListener("submit", function (e) {
    var form = e.target, choice = e.submitter && e.submitter.value;
    if (!form.matches("form.scheme") || !choice) return;
    pendingScheme = choice;
    applyScheme(choice);
  });
  // Judged by the submit's own target: htmx dispatches a detached form's
  // events on document, and a swap may repoint ctx.sourceElement.
  document.addEventListener("htmx:finally:request", function (e) {
    var ctx = e.detail && e.detail.ctx, submit = ctx && ctx.sourceEvent;
    if (!submit || !submit.submitter || !submit.target.matches || !submit.target.matches("form.scheme")) return;
    var choice = submit.submitter.value;
    if (ctx.response && ctx.response.status < 400) savedScheme = choice;
    if (choice !== pendingScheme) return; // replaced by a later click
    pendingScheme = null;
    // An unsaved choice would revert at the next full load; revert it now.
    if (savedScheme !== choice) applyScheme(savedScheme);
  });
  // htmx swaps only <body>: the fresh nav presses the saved choice, which
  // another tab may have changed. A post still in flight keeps this tab's.
  function adoptSavedScheme() {
    var pressed = document.querySelector('form.scheme [aria-pressed="true"]');
    if (pressed && !pendingScheme) savedScheme = pressed.value;
    applyScheme(pendingScheme || savedScheme);
  }
  // A theme that sets color-scheme itself wins over the reader, so the
  // switch would do nothing: hide it. Probed once per set of stylesheets.
  var schemeSheets, schemeForced = false;
  function syncSchemeSwitch() {
    if (!document.querySelector("form.scheme")) return;
    stylesSettled().then(function (settled) {
      var form = document.querySelector("form.scheme");
      var sheets = Array.prototype.map.call(
        document.querySelectorAll('link[rel="stylesheet"]'), function (link) { return link.href; }).join(" ");
      if (sheets !== schemeSheets) {
        // Both probes run before any paint.
        var root = document.documentElement, chosen = root.dataset.scheme || "auto";
        root.dataset.scheme = "light";
        var light = isDarkAt(document.body);
        root.dataset.scheme = "dark";
        schemeForced = isDarkAt(document.body) === light;
        root.dataset.scheme = chosen;
        schemeSheets = settled ? sheets : null; // a sheet still loading may yet force
      }
      if (form) form.hidden = schemeForced;
    });
  }

  // --- KaTeX -------------------------------------------------------------
  // The markdown adapter passes \( … \), \[ … \] and $$ … $$ through
  // verbatim; auto-render scans text nodes for those delimiters. Cheap
  // textContent probe gates the (large) library fetch.
  function renderMath(root) {
    var text = root.textContent;
    if (text.indexOf("\\(") === -1 && text.indexOf("$$") === -1 && text.indexOf("\\[") === -1) return;
    Promise.all([
      loadCSS("/static/vendor/katex.min.css"),
      loadScript("/static/vendor/katex.min.js"),
    ])
      .then(function () { return loadScript("/static/vendor/katex-auto-render.min.js"); })
      .then(function () {
        window.renderMathInElement(root, {
          delimiters: [
            { left: "$$", right: "$$", display: true },
            { left: "\\[", right: "\\]", display: true },
            { left: "\\(", right: "\\)", display: false },
          ],
          // Leave unparseable TeX as source text rather than a thrown
          // error aborting the whole scan.
          throwOnError: false,
          // Never evaluate \href and friends from org-authored content.
          trust: false,
        });
        reflowReader();
      })
      .catch(function (err) {
        // Library failed to load — TeX stays readable source (the
        // designed degradation); log for debuggability, never throw.
        console.warn("katex island unavailable:", err);
      });
  }

  function scan(root) {
    renderMermaid(root);
    renderMath(root);
    hydrateMaps(root);
    holdPaneMaps(root);
    wakeCopy(root);
    root.querySelectorAll(".ask-reuse[hidden]").forEach(function (button) { button.hidden = false; });
  }

  // --- copy mark:// address (c) — #94 ----------------------------------
  // Pane heads and edit meta lines carry the icon button, born hidden and
  // woken here so JS off leaves plain text. Each heading of an article that
  // names its address (data-mark) gets a clone copying mark://…#anchor.
  function wakeCopy(root) {
    if (!root.querySelectorAll) return;
    root.querySelectorAll("button.copy-mark[hidden]").forEach(function (b) { b.hidden = false; });
    var proto = document.getElementById("copy-mark-proto");
    if (!proto) return;
    root.querySelectorAll(".doc-body[data-mark] :is(h1, h2, h3, h4, h5, h6)[id]").forEach(function (h) {
      if (h.querySelector(".copy-anchor")) return;
      var b = proto.content.firstElementChild.cloneNode(true);
      b.classList.add("copy-anchor");
      b.hidden = false;
      b.setAttribute("data-copy", h.closest("[data-mark]").getAttribute("data-mark") + "#" + h.id);
      b.title = "Copy section address";
      b.setAttribute("aria-label", "Copy section address");
      h.appendChild(b);
    });
  }
  function copyAddress(button) {
    var text = button.getAttribute("data-copy") || "";
    // The pane's own button carries a #fragment along when it lands in
    // the same pane, so a pasted address opens on the section being read.
    if (!button.classList.contains("copy-anchor") &&
        fragmentTarget(button.closest(".pane, .reader-panel") || document, location.hash.slice(1))) {
      text += location.hash;
    }
    function done(state) {
      var label = button.querySelector(".copy-label");
      if (label) label.textContent = state;
      button.classList.toggle("copied", state === "copied");
      clearTimeout(button._copied);
      button._copied = setTimeout(function () {
        button.classList.remove("copied");
        if (label) label.textContent = "copy";
      }, 1500);
    }
    // No secure context (plain http:// dev host): the legacy command copies
    // a selection, so stage the text in a throwaway textarea.
    function legacyCopy() {
      var stage = document.createElement("textarea"), ok = false;
      stage.value = text;
      stage.setAttribute("readonly", "");
      stage.style.position = "fixed";
      stage.style.opacity = "0";
      document.body.appendChild(stage);
      stage.select();
      try { ok = document.execCommand("copy"); } catch (_) { ok = false; }
      stage.remove();
      done(ok ? "copied" : "failed");
    }
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(function () { done("copied"); }, legacyCopy);
      return;
    }
    legacyCopy();
  }
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("button.copy-mark");
    if (b) copyAddress(b);
  });
  document.addEventListener("keydown", function (e) {
    if (!bareKey(e, "c")) return;
    var b = document.querySelector(".reader-backdrop button.copy-mark:not(.copy-anchor)") ||
      document.querySelector(".pane.focused button.copy-mark:not(.copy-anchor)") ||
      document.querySelector("button.copy-mark:not(.copy-anchor)");
    if (!b) return;
    e.preventDefault();
    copyAddress(b);
  });

  // --- reading room navigation -------------------------------------------
  // Keep the same anchors and keyboard bindings when the masthead narrows.
  var narrowRoom = window.matchMedia("(max-width: 45rem)");
  function placeNavLinks() {
    var links = document.querySelector(".masthead .nav-links");
    if (!links) return;
    var menu = document.getElementById("library-options");
    if (narrowRoom.matches) menu.prepend(links);
    else if (menu.contains(links)) document.querySelector(".nav-search").before(links);
  }
  narrowRoom.addEventListener("change", placeNavLinks);

  // The trail can outgrow even a wide window. Measure the actual typeset row,
  // then offer the same links as a numbered list when they won't fit.
  function fitTrail() {
    var list = document.querySelector(".dock-trail");
    if (!list || !list.parentElement.clientWidth) return;
    var related = document.querySelector(".dock-related");
    if (related) related.hidden = false;
    if (!list.matches(":popover-open")) {
      list.removeAttribute("popover");
      if (list.scrollWidth > list.clientWidth) list.setAttribute("popover", "auto");
    }
    if (related) fitSuggestions(list.parentElement.querySelector(".dock-onward"), related);
  }
  // A short list can replace the button entirely. Otherwise keep Related
  // and show up to two complete names in the space left by the trail.
  function fitSuggestions(group, related) {
    group.hidden = narrowRoom.matches;
    if (group.hidden) return;
    var links = Array.from(group.querySelectorAll(".preview-host"));
    links.forEach(function (host) { host.hidden = false; });
    var widths = links.map(function (host) {
      var a = host.firstElementChild;
      return a.scrollWidth > a.clientWidth ? Infinity : host.getBoundingClientRect().width;
    });
    var bounds = group.getBoundingClientRect();
    var start = bounds.left + group.firstElementChild.getBoundingClientRect().width;
    if (links.length <= 2 && !related.matches(":focus, :has(+ :popover-open)") &&
        widths.reduce(function (a, b) { return a + b; }) <= related.getBoundingClientRect().right - start) {
      related.hidden = true;
      return;
    }
    var room = bounds.right - start, count = 0;
    links.forEach(function (host, i) {
      host.hidden = count >= 2 || widths[i] > room;
      if (host.hidden) return;
      room -= widths[i];
      count++;
    });
    group.hidden = !count;
  }

  function mountNavigation() {
    placeNavLinks();
    var dock = document.querySelector("details.dock");
    if (!dock) return;
    // A reader who put the trail away should get the same space on the next
    // page. Private browsing may disallow storage. The fold still works.
    var key = "demarkus:trail-folded";
    try { if (sessionStorage.getItem(key) === "1") dock.open = false; } catch (_) { /* use default */ }
    dock.addEventListener("toggle", function () {
      if (!dock.isConnected) return;
      try {
        if (dock.open) sessionStorage.removeItem(key);
        else sessionStorage.setItem(key, "1");
      } catch (_) { /* best effort */ }
      if (dock.open) fitTrail();
      showAllProgress();
    });
    var list = dock.querySelector(".dock-trail");
    list.addEventListener("toggle", function () {
      if (!list.matches(":popover-open")) { fitTrail(); return; }
      var current = list.querySelector(".active");
      list.scrollTop = current.offsetTop - (list.clientHeight - current.offsetHeight) / 2;
    });
    fitTrail();
  }
  function fitRoom() {
    fitTrail();
    showFocusedPane();
    showAllProgress();
  }
  document.fonts.addEventListener("loadingdone", fitRoom);

  // A keyboard shortcut can summon a dialog from inside a native popover.
  // Lower the popover first and return focus to its still-visible button.
  function dialogOpener(trigger) {
    var opener = trigger || document.activeElement;
    var menu = document.querySelector(".paper-menu:popover-open, .dock-trail:popover-open");
    if (menu) {
      if (!trigger || menu.contains(opener)) opener = menu.previousElementSibling;
      menu.hidePopover();
    }
    return opener;
  }

  // --- trail canvas ------------------------------------------------------
  // Horizontal-only, on the canvas scroller itself: scrollIntoView with a
  // pane taller than the viewport also aligned its top edge with the
  // viewport, scrolling the page down past the nav — the canvas's own
  // scrollLeft is the only axis "into view" ever meant here.
  function showFocusedPane() {
    var pane = document.querySelector(".pane.focused");
    var canvas = pane && pane.closest && pane.closest("main.canvas");
    if (!pane || !canvas) return;
    var pr = pane.getBoundingClientRect();
    var cr = canvas.getBoundingClientRect();
    if (pr.right > cr.right) canvas.scrollLeft += pr.right - cr.right;
    if (pr.left < cr.left) canvas.scrollLeft -= cr.left - pr.left;
  }

  // --- section fragments (#123) ------------------------------------------
  // A #fragment names a section of the reader, else the focused pane. Heading
  // ids repeat across panes, and the browser's jump (and htmx's) scrolls every
  // ancestor of the first one, page included; here only its own scroller moves.
  function fragmentTarget(scope, id) {
    if (!scope || !id) return null;
    try { id = decodeURIComponent(id); } catch (_) { /* malformed escape: match raw */ }
    return scope.querySelector("#" + CSS.escape(id));
  }
  function sectionTarget(id) {
    var reader = document.querySelector(".reader-backdrop:not(.meta-backdrop) .reader-panel");
    return fragmentTarget(reader || document.querySelector(".pane.focused"), id);
  }
  // A sticky head covers the top of its scroller, including in Reader.
  function readingHead(view) {
    return view.querySelector(":scope > .pane-head, :scope > .reader-panel > .reader-head");
  }
  function readingEdge(view) {
    var head = readingHead(view);
    return head ? view.getBoundingClientRect().top + head.getBoundingClientRect().height : 0;
  }
  function showSection(id) {
    var target = sectionTarget(id);
    if (target) scrollToSection(target);
  }
  function scrollToSection(target) {
    var pane = target.closest(".pane");
    var scroller = target.closest(".reader-backdrop") ||
      (document.body.classList.contains("pane-scroll") ? pane : document.scrollingElement);
    if (scroller._book) {
      var i = Array.prototype.findIndex.call(passageBlocks(scroller), function (block) { return block.contains(target); });
      turnBook(scroller, bookColumn(scroller._book, target.getBoundingClientRect()), { index: i, offset: -10 });
      return;
    }
    function align() {
      scroller.scrollTop += target.getBoundingClientRect().top - readingEdge(scroller) -
        parseFloat(getComputedStyle(target).scrollMarginTop);
    }
    align();
    // WebKit can finish loading a page before its fonts. Realign after
    // the text reflows, unless the reader has already moved on.
    if (document.fonts.status === "loading") {
      var top = scroller.scrollTop;
      document.fonts.ready.then(function () {
        if (target.isConnected && scroller.scrollTop === top) align();
      });
    }
  }
  // Same-document hash changes (in-page links, back/forward, the address bar)
  // to a section skip the browser's jump; "#", "#top" or an unknown id keep it.
  // Enter on the current URL jumps too, with no hash change. Without the
  // Navigation API every jump is the browser's.
  if (window.navigation) {
    navigation.addEventListener("navigate", function (e) {
      var url = new URL(e.destination.url);
      var id = e.canIntercept && e.destination.sameDocument &&
        (e.hashChange || url.href === location.href) && url.hash.slice(1);
      if (!sectionTarget(id)) return;
      e.intercept({ scroll: "manual", handler: function () { showSection(id); } });
    });
  }
  // A boosted link with a #fragment: htmx scrolls its anchor into view right
  // after after:swap. History already holds the anchor, so take it from htmx.
  document.addEventListener("htmx:after:swap", function (e) {
    var req = e.detail && e.detail.ctx && e.detail.ctx.request;
    if (!req || !req.anchor) return;
    showSection(req.anchor);
    req.anchor = "";
  });

  // Page navigation cross-fades; camera and graph exploration stay immediate.
  document.addEventListener("htmx:config:request", function (e) {
    var ctx = e.detail && e.detail.ctx, t = ctx && ctx.target;
    if (!ctx || calm.matches) return;
    if (typeof t === "string") t = document.querySelector(t);
    if (t === document.body) ctx.transition = true;
  });

  // A hidden tab asks no one who is here, as it holds no stream: an unattended
  // fetch would keep a forgotten tab's session alive. It asks again on return.
  document.addEventListener("htmx:config:request", function (e) {
    var from = e.detail && e.detail.ctx && e.detail.ctx.sourceElement;
    if (document.hidden && from instanceof Element && from.matches(".presence")) e.preventDefault();
  });
  document.addEventListener("visibilitychange", function () {
    if (document.hidden) return;
    document.querySelectorAll(".presence").forEach(function (el) { el.dispatchEvent(new Event("refresh")); });
  });

  // A failed page navigation would leave the old page standing (hx-status
  // swap:none, page.html): load it in full so the server's error page shows.
  // Redirects (HX-Redirect) and non-GET submits are htmx's to handle.
  document.addEventListener("htmx:response:error", function (e) {
    var ctx = e.detail && e.detail.ctx;
    if (!ctx || ctx.target !== document.body || ctx.request.method !== "GET") return;
    if (ctx.response.raw.headers.has("HX-Redirect")) return;
    window.location.assign(ctx.request.action);
  });

  // htmx boosts only tagName "A", never an SVG <a>, so graph and map nodes
  // reloaded the page: hand the click to a hidden HTML anchor. Aggregates
  // (own hx-get) and modified clicks (new tab) are left alone.
  document.addEventListener("click", function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var node = e.target.closest && e.target.closest("svg a[href]");
    if (!node || node.hasAttribute("hx-get") || !window.htmx) return;
    if (node.hasAttribute("data-recenter") && node.closest(".graph-panel.exploring")) return;
    var proxy = document.createElement("a");
    proxy.href = node.getAttribute("href");
    proxy.hidden = true;
    document.body.appendChild(proxy);
    window.htmx.process(proxy);
    proxy.addEventListener("htmx:after:request", function () { proxy.remove(); });
    e.preventDefault();
    proxy.click();
  });

  // --- reading position and progress ----------------------------------
  // Every click rebuilds the canvas, so panes would land at their top: keep
  // each document's reading (pane head's world+path) for the session: its
  // scroll offset, and for a document how far it is read and how long it runs.
  // Presentational only; storage failing just means starting at the top.
  var positionsKey = "demarkus:readings", positionsMax = 300;
  var positions = (function () {
    // Anything but a plain object would make every later save throw.
    try {
      var saved = JSON.parse(sessionStorage.getItem(positionsKey));
      return saved && typeof saved === "object" && !Array.isArray(saved) ? saved : {};
    } catch (err) { return {}; }
  })();
  function scrollPanes() {
    return document.querySelectorAll("body.pane-scroll .pane:not(.spine)");
  }
  function paneKey(pane) {
    return pane.getAttribute("data-key") || "";
  }
  function savePositions() {
    var reader = document.querySelector(".reader-backdrop");
    if (reader && reader._pane && readerPosition(reader) !== reader._initialPosition) {
      restorePassage(reader._pane, passageAt(reader));
    }
    scrollPanes().forEach(function (p) {
      var k = paneKey(p);
      if (!k) return;
      delete positions[k]; // re-insert so the newest stays last when trimming
      var reading = progressEl(p) ? measureProgress(p) : {};
      reading.top = Math.round(p.scrollTop);
      positions[k] = reading;
    });
    var keys = Object.keys(positions);
    keys.slice(0, Math.max(0, keys.length - positionsMax)).forEach(function (k) { delete positions[k]; });
    try { sessionStorage.setItem(positionsKey, JSON.stringify(positions)); } catch (err) { /* private mode: keep in memory */ }
  }
  function restorePanePosition(pane) {
    // A floor can be shorter than its saved position until catalogs load.
    // Remember the clamped position so a reader's own scroll takes priority.
    var reading = positions[paneKey(pane)], top = (reading && reading.top) || 0;
    pane.scrollTop = top;
    pane._restoreTop = pane.scrollTop < top ? pane.scrollTop : null;
  }
  function restorePositions() {
    scrollPanes().forEach(restorePanePosition);
  }
  // E-reader furniture: a document pane's head reads "38% · 6 min left".
  // Only a document or listing body carries data-mark; a listing is not read.
  var wordsPerMinute = 230;
  function progressEl(pane) {
    var body = pane.querySelector(".doc-body"), head = readingHead(pane);
    if (!body || !head || !body.hasAttribute("data-mark") || body.querySelector(".listing")) return null;
    var el = head.querySelector(".pane-progress");
    if (!el) {
      var running = head.querySelector(".reader-running");
      el = (running || head).appendChild(document.createElement("span"));
      el.className = "pane-progress";
      pane._words = (body.textContent.match(/\S+/g) || []).length;
      if (running) pane.querySelector(".reader-estimate").textContent = readingMinutes(pane) + " min read";
    }
    return el;
  }
  function readingMinutes(pane) {
    return Math.max(1, Math.round(pane._words / wordsPerMinute));
  }
  // done is null for a document that fits its pane: nothing to scroll through.
  function measureProgress(pane) {
    if (pane._book) {
      var last = pane._book.last;
      return { minutes: readingMinutes(pane), done: last ? pane._book.page / last : null };
    }
    var max = pane.scrollHeight - pane.clientHeight;
    // Reader leaves white space below the last line.
    if (pane.matches(".reader-backdrop")) {
      max = pane.scrollTop + pane.querySelector(".doc-body").getBoundingClientRect().bottom -
        pane.getBoundingClientRect().bottom;
    }
    return { minutes: readingMinutes(pane),
             done: max > 0 ? Math.min(1, pane.scrollTop / max) : null };
  }
  function timeLeft(progress) {
    if (progress.done === null) return progress.minutes + " min read";
    if (percentRead(progress) === 100) return "end";
    return Math.ceil(progress.minutes * (1 - progress.done)) + " min left";
  }
  function percentRead(progress) {
    return progress.done === null ? 100 : Math.round(progress.done * 100);
  }
  function progressText(progress) {
    var percent = percentRead(progress);
    if (progress.done === null || !percent) return progress.minutes + " min read";
    return percent + "% \u00b7 " + timeLeft(progress);
  }
  function showProgress(pane, el) {
    el = el || progressEl(pane);
    if (!el) return;
    var text = progressText(measureProgress(pane));
    if (el.textContent !== text) el.textContent = text;
    if (pane._outline) showReaderSection(pane);
  }
  // A collapsed document (spine.html) shows the reading it was left at: the
  // thumb index fills to it, and the peek marks the section the reader is in.
  function showSpineProgress() {
    document.querySelectorAll(".pane.spine").forEach(function (spine) {
      // Only a document's spine has the furniture; a graph pane shares its key.
      var reading = positions[paneKey(spine)];
      var left = spine.querySelector(".spine-left"), label = spine.querySelector(".spine-progress");
      if (!left || !label || !reading || !reading.minutes) return;
      var percent = percentRead(reading), here = null;
      spine.style.setProperty("--read", percent + "%");
      spine.querySelectorAll("[data-at]").forEach(function (mark) {
        var read = Number(mark.getAttribute("data-at")) <= percent;
        mark.classList.toggle("read", read);
        mark.classList.remove("here"); // re-marked below, so a rerun moves it
        if (read && mark.parentNode.classList.contains("peek-sections")) here = mark;
      });
      if (here) here.classList.add("here");
      left.textContent = timeLeft(reading);
      label.textContent = progressText(reading);
    });
  }
  // Every span is added before any pane is measured: one layout, not one each.
  function showAllProgress() {
    var panes = Array.from(scrollPanes());
    var reader = document.querySelector(".reader-backdrop:not(.meta-backdrop)");
    if (reader) panes.push(reader);
    var els = panes.map(progressEl);
    panes.forEach(function (p, i) { if (els[i]) showProgress(p, els[i]); });
  }
  document.addEventListener("scroll", function (e) {
    var pane = e.target.closest && e.target.closest("body.pane-scroll .pane, .reader-backdrop");
    if (pane && pane._restoreTop != null && pane.scrollTop !== pane._restoreTop) pane._restoreTop = null;
    if (!pane || pane._progressFrame) return;
    pane._progressFrame = requestAnimationFrame(function () { pane._progressFrame = null; showProgress(pane); });
  }, { capture: true, passive: true });
  // Saved before a page swap, restored on settle (below): settle runs inside
  // the view transition, before the new state is captured, so no jump.
  document.addEventListener("htmx:before:swap", function (e) {
    if (e.detail && e.detail.ctx && e.detail.ctx.target === document.body) {
      savePositions();
      // A spine has no textarea. Keep the last draft in memory until the
      // conversation leaves the trail or the reader starts a new one.
      var source = e.detail.ctx.sourceElement;
      var box = document.querySelector(".ask-input");
      if (source && source.closest && source.closest(".ask-reset")) askDraft = "";
      else if (box) askDraft = box.value;
      stopGraph();
      releaseBackground();
      endPan(false);
      stopMotion();
    }
  });
  window.addEventListener("pagehide", savePositions);

  // A click highlights the pane locally. Changing URL focus would collapse
  // the panes to its right. Links and form controls keep their own behavior.
  document.addEventListener("click", function (e) {
    var pane = e.target.closest && e.target.closest(".pane.body, .pane.focused");
    if (!pane) return;
    if (e.target.closest("a, button, input, textarea, select, label, summary")) return;
    document.querySelectorAll(".pane.engaged").forEach(function (p) { p.classList.remove("engaged"); });
    pane.classList.add("engaged");
  });

  // Both views share the same history. Keep the selection, open names and
  // sort order local to this copy of Details, including when Reader is open.
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest(".contributor-list button");
    if (!button) return;
    var list = button.closest(".contributor-list");
    var timeline = list.querySelector(".credit-timeline");
    if (button.matches(".credit-retry")) {
      var section = list.closest(".contributors");
      section.querySelector("summary").focus({ preventScroll: true });
      section.querySelector(".contributor-body").textContent = "Checking editions…";
      section.dispatchEvent(new Event("retrycredits"));
    } else if (button.matches(".credit-sort")) {
      timeline.replaceChildren(...Array.from(timeline.children).reverse());
      timeline.scrollTop = 0;
      var oldest = timeline.toggleAttribute("data-oldest");
      button.querySelector("span").textContent = oldest ? "Oldest first" : "Newest first";
    } else if (button.hasAttribute("data-credit-view")) {
      list.querySelectorAll("[data-credit-view]").forEach(function (choice) {
        choice.setAttribute("aria-pressed", String(choice === button));
      });
      timeline.hidden = button.dataset.creditView !== "timeline";
      list.querySelector(".credit-overview").hidden = !timeline.hidden;
      var sort = list.querySelector(".credit-sort");
      if (sort) sort.hidden = timeline.hidden;
    }
  });

  // --- reader overlay (R4) -----------------------------------------------
  function readerPosition(view) {
    return view._book ? view._book.mark : view.scrollTop;
  }
  // The trail and Reader need the same anchors, including fences and
  // rows inside lists, blockquotes and callouts. Reader adds table frames.
  function passageBlocks(view) {
    return view.querySelector(".doc-body").querySelectorAll(
      ":scope > :not(ul, ol, table, .reader-table), li, pre, tr, :is(li, blockquote, .callout-body) > p");
  }
  function passageBox(blocks, i) {
    var box = blocks[i].getBoundingClientRect();
    // Stop at the first nested anchor so the parent never masks it.
    var next = blocks[i + 1];
    if (next && blocks[i].contains(next)) box.height = next.getBoundingClientRect().top - box.top;
    return box;
  }
  // WebKit can split a scrolled table's client rects across several
  // columns. A row's offset inside the table stays reliable.
  function frameBox(frame, block) {
    if (frame === block) return { top: 0, height: frame.scrollHeight };
    return { top: block.offsetTop, height: block.offsetHeight };
  }
  // Plain fences wrap in the trail. Find the source line at the reading
  // edge without inserting a DOM element for every line of a long listing.
  function codeLine(pre, place) {
    var text = (pre.querySelector("code") || pre).firstChild;
    if (!text || text.nodeType !== Node.TEXT_NODE || text.nextSibling) return null;
    var starts = [0], source = text.data, line = place.line;
    for (var i = source.indexOf("\n"); i >= 0 && i + 1 < source.length; i = source.indexOf("\n", i + 1)) {
      starts.push(i + 1);
    }
    if (starts.length < 2 || line >= starts.length) return null;
    var reader = pre.closest(".reader-backdrop"), book = reader && reader._book;
    var range = document.createRange(), origin = pre.getBoundingClientRect();
    var pageHeight = book && book.flow.getBoundingClientRect().height;
    function top(n) {
      if (n === starts.length) return pre.scrollHeight - parseFloat(getComputedStyle(pre).paddingBottom);
      range.setStart(text, starts[n]);
      range.setEnd(text, starts[n] + 1);
      var rect = range.getBoundingClientRect(), y = rect.top - origin.top + pre.scrollTop;
      // WebKit reports offscreen ranges in adjacent CSS columns. Convert
      // those column steps back to distance down the code block.
      if (book) {
        var columns = Math.round((rect.left - origin.left + pre.scrollLeft) / book.step);
        y += columns * pageHeight;
      }
      return y;
    }
    if (line == null) {
      var end = starts.length;
      line = 0;
      while (line + 1 < end) {
        var mid = Math.floor((line + end) / 2);
        if (top(mid) <= place.offset + 12) line = mid;
        else end = mid;
      }
    }
    var start = top(line), height = top(line + 1) - start;
    return height > 0 ? { index: line, top: start, height: height } : null;
  }
  // Both switching views and changing type reflow the article. Match the
  // first visible block and the fraction read within it across layouts.
  function passageAt(from) {
    var mark = from._book && from._book.mark, frame = mark && mark.frame;
    if (from._book && !frame) return mark;
    if (!frame && from.scrollTop <= 0) return null;
    var blocks = passageBlocks(from);
    var edge = frame ? frame.scrollTop : readingEdge(from);
    for (var i = 0; i < blocks.length; i++) {
      if (frame && !frame.contains(blocks[i])) continue;
      var box = frame ? frameBox(frame, blocks[i]) : passageBox(blocks, i);
      if (!box.height || box.top + box.height <= edge + 12) continue;
      var place = { index: i, offset: edge - box.top, height: box.height };
      if (place.offset > 0 && blocks[i].matches("pre:not(.chroma, .mermaid)")) {
        var line = codeLine(blocks[i], place);
        if (line) {
          place.line = line.index;
          place.offset -= line.top;
          place.height = line.height;
        }
      }
      return place;
    }
    return frame ? bookPassage(from) : { index: blocks.length };
  }
  function passageOffset(place, height, block) {
    var line = block && place.line != null && codeLine(block, place);
    if (line) height = line.height;
    var offset = place.offset > 0 ? place.offset * height / place.height : place.offset;
    return line ? line.top + offset : offset;
  }
  function restorePassage(to, place) {
    if (to._book) {
      turnBook(to, passageColumn(to, place), place);
      return;
    }
    if (!place) { to.scrollTop = 0; return; }
    var blocks = passageBlocks(to);
    if (!blocks[place.index]) { to.scrollTop = to.scrollHeight; return; }
    var target = passageBox(blocks, place.index);
    // WebKit truncates fractional offsets. Round once so repeated type
    // changes don't walk the same paragraph down the page.
    var offset = passageOffset(place, target.height, blocks[place.index]);
    to.scrollTop = Math.round(to.scrollTop + target.top - readingEdge(to) + offset);
  }

  // Each pair of CSS columns is a spread. Work in zero-based columns
  // and keep a passage for the next reflow or return to the trail.
  var bookRoom = window.matchMedia("(min-width: 64rem) and (min-height: 32rem)");
  function bookColumn(book, rect) {
    var x = book.flow.scrollLeft + rect.left - book.flow.getBoundingClientRect().left;
    return Math.floor(x / book.step);
  }
  // A scrolled cell can lie several columns away from its page.
  function pageBlock(element) {
    return element.closest(".reader-table") || element;
  }
  // A paragraph can start near the foot of a page and continue over
  // several columns. Its fragments need not be equal in height.
  function passageColumn(reader, place) {
    if (!place) return 0;
    var block = passageBlocks(reader)[place.index];
    if (!block) return reader._book.last;
    var frame = pageBlock(block), rects = frame.getClientRects(), height = 0, part = 0;
    if (!rects.length) return 0;
    if (frame.matches(".reader-table, pre") && frame.scrollHeight > frame.clientHeight) {
      var target = frameBox(frame, block);
      frame.scrollTop = Math.round(target.top + passageOffset(place, target.height, block));
      frame._readingTop = frame.scrollTop;
    }
    if (rects.length > 1 && place.offset > 0) {
      for (var j = 0; j < rects.length; j++) height += rects[j].height;
      var offset = passageOffset(place, height);
      while (part + 1 < rects.length && offset >= rects[part].height) offset -= rects[part++].height;
    }
    return bookColumn(reader._book, rects[part]);
  }
  function measureBook(reader) {
    var flow = reader.querySelector(".pane-cols");
    var step = (flow.getBoundingClientRect().width + parseFloat(getComputedStyle(flow).columnGap)) / 2;
    var book = { flow: flow, step: step };
    book.count = bookColumn(book, reader.querySelector(".reader-end").getBoundingClientRect()) + 1;
    book.last = 2 * Math.floor((book.count - 1) / 2);
    return book;
  }
  function bookMark(reader) {
    var book = reader._book;
    // Turning away leaves a listing or table scrolled. On return, use
    // the visible content before falling back to the start of the spread.
    var frames = book.flow.querySelectorAll(":is(pre, .reader-table)[tabindex]");
    for (var f = 0; f < frames.length; f++) {
      if (!frames[f].scrollTop) continue;
      var page = bookColumn(book, frames[f].getBoundingClientRect());
      if (page === book.page || page === book.page + 1) return { frame: frames[f] };
    }
    return bookPassage(reader);
  }
  function bookPassage(reader) {
    var book = reader._book;
    if (!book.page) return null;
    var left = book.flow.getBoundingClientRect().left, blocks = passageBlocks(reader);
    for (var i = 0; i < blocks.length; i++) {
      var rects = pageBlock(blocks[i]).getClientRects();
      if (!rects.length || rects[rects.length - 1].left < left) continue;
      var next = blocks[i + 1];
      if (next && blocks[i].contains(next) && pageBlock(next).getBoundingClientRect().left < left) continue;
      var height = 0, offset = 0;
      for (var j = 0; j < rects.length; j++) {
        height += rects[j].height;
        if (rects[j].left < left) offset += rects[j].height;
      }
      return { index: i, offset: offset, height: height };
    }
    return { index: blocks.length };
  }
  function turnBook(reader, column, place) {
    var book = reader._book, nav = reader.querySelector(".reader-pages");
    book.page = Math.max(0, Math.min(book.last, 2 * Math.floor(column / 2)));
    book.flow.scrollLeft = Math.round(book.step * book.page);
    book.mark = place === undefined ? bookMark(reader) : place;
    nav.querySelector('[value="-1"]').disabled = book.page === 0;
    nav.querySelector('[value="1"]').disabled = book.page === book.last;
    var pages = String(book.page + 1);
    if (book.page + 1 < book.count) pages += "–" + (book.page + 2);
    nav.querySelector("output").value = pages + " of " + book.count;
    showProgress(reader);
  }
  function movePages(reader, delta) {
    var book = reader._book;
    if (book && book.page + delta >= 0 && book.page + delta <= book.last) turnBook(reader, book.page + delta);
  }
  document.addEventListener("keydown", function (e) {
    if (e.metaKey || e.ctrlKey || e.altKey || typingIn(e)) return;
    var delta = { ArrowLeft: -2, ArrowRight: 2, PageUp: -2, PageDown: 2 }[e.key];
    if (e.key === " " && e.target.closest && !e.target.closest("button, summary")) delta = e.shiftKey ? -2 : 2;
    if (!delta) return;
    var reader = document.querySelector(".reader-backdrop:not([inert])");
    if (!reader || reader.querySelector(".reader-head :popover-open")) return;
    // WebKit can focus a scroller without moving it on arrow keys.
    // Leave some overlap so the reader can follow a row.
    var block = e.target.closest && e.target.closest(".reader-panel :is(.reader-table, pre)[tabindex]");
    if (block && e.key.startsWith("Arrow") && block.scrollWidth > block.clientWidth) {
      block.scrollLeft += Math.sign(delta) * block.clientWidth * .8;
    } else if (!reader._book) return;
    else if (block && !e.key.startsWith("Arrow") && block.scrollHeight > block.clientHeight) {
      block.scrollTop += Math.sign(delta) * block.clientHeight * .8;
    } else movePages(reader, delta);
    e.preventDefault();
  });
  function mountPageTurns(reader) {
    reader.querySelector(".reader-pages").addEventListener("click", function (e) {
      var button = e.target.closest("button");
      if (button) movePages(reader, 2 * Number(button.value));
    });
    // Keyboard focus can travel to a link on a page outside the spread.
    reader.querySelector(".pane-cols").addEventListener("focusin", function (e) {
      var book = reader._book;
      if (!book) return;
      var page = bookColumn(book, pageBlock(e.target).getBoundingClientRect());
      if (page < book.page || page > book.page + 1) turnBook(reader, page);
    });
    // Treat a trackpad gesture and its momentum as one page turn.
    var lastWheel = 0, distance = 0, turned = false;
    reader.addEventListener("wheel", function (e) {
      if (!reader._book || e.ctrlKey || e.target.closest(".paper-menu, pre, .reader-table[tabindex]")) return;
      if (e.timeStamp - lastWheel > 175) { distance = 0; turned = false; }
      lastWheel = e.timeStamp;
      distance += Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if (turned || Math.abs(distance) < (e.deltaMode ? 1 : 36)) return;
      turned = true;
      movePages(reader, 2 * Math.sign(distance));
    }, { passive: true });
  }

  // The settings follow the reader across documents, outside the trail URL.
  var typeKey = "demarkus:reader", typeSize = 20, lineWidth = "standard", layout = "single";
  try {
    var prefs = JSON.parse(localStorage.getItem(typeKey));
    if (prefs && Number.isInteger(prefs.size) && prefs.size >= 15 && prefs.size <= 28) typeSize = prefs.size;
    if (prefs && ["narrow", "standard", "wide"].includes(prefs.width)) lineWidth = prefs.width;
    if (prefs && prefs.layout === "book") layout = "book";
  } catch (_) { /* use the defaults when storage is unavailable */ }

  // A filtered table clips fixed descendants. Keep the card in its link's
  // focus and hover subtree, but paint it in the browser's top layer.
  function mountTablePreview(card) {
    if (card.hasAttribute("popover")) return;
    card.popover = "manual";
    var host = card.parentElement, reader = host.closest(".reader-backdrop");
    function place() { positionTablePreview(card); }
    function sync(e) {
      if (e && host.contains(e.relatedTarget)) return;
      // Chrome can clear the host's :focus-within while focusing the
      // top-layer title between mouse-down and mouse-up.
      if (host.contains(document.activeElement) || host.matches(":hover") || card.matches(":hover")) {
        reader.addEventListener("scroll", place, true);
        place();
      } else {
        reader.removeEventListener("scroll", place, true);
        card.hidePopover();
      }
    }
    ["mouseenter", "mouseleave", "focusin", "focusout"].forEach(function (event) {
      host.addEventListener(event, sync);
    });
    sync();
  }
  function positionTablePreview(card) {
    // Focus can remain on the link after scrolling its table or turning a page.
    var link = card.previousElementSibling.getBoundingClientRect();
    var frame = card.closest(".reader-table").getBoundingClientRect();
    var visible = link.right > Math.max(0, frame.left) && link.left < Math.min(innerWidth, frame.right) &&
      link.bottom > Math.max(0, frame.top) && link.top < Math.min(innerHeight, frame.bottom);
    if (!card.togglePopover(visible)) return;
    // WebKit can anchor to the edge of the scrollport instead of the
    // link. Leave no gap for the pointer to cross on its way to the title.
    var box = card.getBoundingClientRect();
    var above = link.top - box.height;
    card.style.top = (above >= 0 ? above : link.bottom) + "px";
    card.style.left = Math.max(0, Math.min(link.left, innerWidth - box.width)) + "px";
  }
  function mountReaderBlocks(reader) {
    var article = reader.querySelector(".doc-body");
    article.querySelectorAll("table").forEach(function (table) {
      if (table.parentElement.matches(".reader-table")) return;
      var frame = document.createElement("div");
      frame.className = "reader-table";
      table.before(frame);
      frame.appendChild(table);
    });
    var frames = article.querySelectorAll(".reader-table, pre");
    // A vertical scroll inside a spread moves the passage. Resolve the
    // row only when leaving or reflowing, never on each wheel event.
    frames.forEach(function (frame) {
      frame.addEventListener("scroll", function () {
        if (reader._book && frame.scrollTop !== frame._readingTop) reader._book.mark = { frame: frame };
        frame._readingTop = frame.scrollTop;
      });
    });
    return function updateBlockFocus() {
      article.querySelectorAll(".preview-card:popover-open").forEach(positionTablePreview);
      frames.forEach(function (frame) {
        frame._readingTop = frame.scrollTop;
        if (frame.scrollWidth > frame.clientWidth || frame.scrollHeight > frame.clientHeight) {
          frame.tabIndex = 0;
        } else frame.removeAttribute("tabindex");
      });
    };
  }
  function mountReaderType(reader) {
    var panel = reader.querySelector(".reader-panel"), menu = reader.querySelector(".reader-type");
    // The masthead is inert. Reuse its one scheme form and pending choice.
    var scheme = document.querySelector(".masthead form.scheme");
    if (scheme) menu.appendChild(scheme);
    mountPageTurns(reader);
    var updateBlockFocus = mountReaderBlocks(reader);
    function typeset() {
      panel.style.setProperty("--reader-size", typeSize / 16 + "rem");
      panel.dataset.width = lineWidth;
      panel.dataset.layout = bookRoom.matches ? layout : "single";
      menu.querySelector(".reader-layout").hidden = !bookRoom.matches;
      reader._book = panel.dataset.layout === "book" ? measureBook(reader) : null;
      updateBlockFocus();
      menu.querySelector("output").value = typeSize;
      menu.querySelector('[value="-1"]').disabled = typeSize === 15;
      menu.querySelector('[value="1"]').disabled = typeSize === 28;
      menu.querySelectorAll(".reader-width button, .reader-layout button").forEach(function (button) {
        button.setAttribute("aria-pressed", String(button.value === lineWidth || button.value === layout));
      });
    }
    typeset();
    // Keep one reference across consecutive adjustments, even if a wider
    // measure briefly puts the passage too close to the bottom to align.
    var place, lastPosition;
    function reflow() {
      if (readerPosition(reader) !== lastPosition) place = passageAt(reader);
      typeset();
      restorePassage(reader, place);
      lastPosition = readerPosition(reader);
      showProgress(reader);
    }
    var opener = menu.previousElementSibling, hint = opener.title;
    menu.addEventListener("beforetoggle", function (e) {
      lastPosition = undefined;
      // The native tooltip can cover the size controls while Aa is open.
      opener.title = e.newState === "open" ? "" : hint;
    });
    menu.addEventListener("click", function (e) {
      var button = e.target.closest(".reader-size button, .reader-width button, .reader-layout button");
      if (!button) return;
      if (button.closest(".reader-size")) typeSize += Number(button.value);
      else if (button.closest(".reader-layout")) layout = button.value;
      else lineWidth = button.value;
      reflow();
      try { localStorage.setItem(typeKey, JSON.stringify({ size: typeSize, width: lineWidth, layout: layout })); }
      catch (_) { /* keep the choice for this page */ }
    });
    reader._reflow = function () {
      if (layout === "book") { reflow(); return; }
      menu.querySelector(".reader-layout").hidden = !bookRoom.matches;
      updateBlockFocus();
      showProgress(reader);
    };
    // Images without intrinsic dimensions can change the page count.
    reader.querySelector(".doc-body").addEventListener("load", reader._reflow, true);
  }
  function reflowReader() {
    var reader = document.querySelector(".reader-backdrop");
    if (reader && reader._reflow) reader._reflow();
  }
  window.addEventListener("resize", reflowReader);
  // WebKit can update the media query after it dispatches resize.
  bookRoom.addEventListener("change", reflowReader);
  document.fonts.addEventListener("loadingdone", reflowReader);

  // Use the headings in this copy of the article. The same ids also
  // exist in the inert pane underneath it.
  function mountReaderContents(reader, doc) {
    var menu = reader.querySelector(".reader-contents");
    var headings = doc.querySelectorAll(":scope > h1:first-child, h2, h3");
    reader._outline = Array.from(headings, function (heading, index) {
      var title = heading.cloneNode(true);
      title.querySelectorAll(".copy-anchor, .preview-card").forEach(function (el) { el.remove(); });
      var link = menu.appendChild(document.createElement("a"));
      link.textContent = title.textContent.trim();
      link.href = location.href.split("#")[0] + (index && heading.id ? "#" + encodeURIComponent(heading.id) : "");
      if (heading.matches("h3")) link.className = "subsection";
      link.addEventListener("click", function (e) {
        if (e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        menu.hidePopover();
        history.replaceState(history.state, "", link.href);
        if (index) scrollToSection(heading);
        else restorePassage(reader, null);
        showReaderSection(reader);
        heading.tabIndex = -1;
        heading.focus({ preventScroll: true });
      });
      return { heading: heading, link: link };
    });
    menu.previousElementSibling.hidden = headings.length < 2;
    menu.addEventListener("toggle", function () {
      if (menu.matches(":popover-open") && reader._section) {
        var active = reader._section.link;
        menu.scrollTop = active.offsetTop - (menu.clientHeight - active.offsetHeight) / 2;
      }
    });
  }
  function showReaderSection(reader) {
    var sections = reader._outline, edge = readingEdge(reader), book = reader._book;
    // Long outlines only need a handful of layout reads per frame.
    var low = 0, high = sections.length;
    while (low + 1 < high) {
      var mid = (low + high) >> 1;
      var rect = sections[mid].heading.getBoundingClientRect();
      var page = book && bookColumn(book, rect);
      if (book ? page < book.page || (page === book.page && rect.top <= edge + 65) : rect.top <= edge + 48) low = mid;
      else high = mid;
    }
    // A short final section can never reach the top. At the bottom
    // prefer the selected heading if visible, otherwise the last one.
    if (book || reader.scrollTop + reader.clientHeight >= reader.scrollHeight - 1) {
      var selected = sections.findIndex(function (section) { return section.link.hash && section.link.hash === location.hash; });
      if (selected >= low && (!book || bookColumn(book, sections[selected].heading.getBoundingClientRect()) <= book.page + 1)) low = selected;
      else if (!book && reader.scrollTop > 0) low = sections.length - 1;
    }
    reader.querySelector(".reader-running").classList.toggle("visible",
      book ? book.page > 0 : sections[0].heading.getBoundingClientRect().bottom <= edge);
    if (reader._section === sections[low]) return;
    if (reader._section) reader._section.link.removeAttribute("aria-current");
    reader._section = sections[low];
    reader._section.link.setAttribute("aria-current", "location");
    reader.querySelector(".reader-section").textContent = reader._section.link.textContent;
  }

  // A page swap replaces both the panel and its trigger. Recover the opener
  // by its URL so Escape returns to the right pane, even in a long trail.
  var readerReturn = "";
  function syncReader() {
    var reader = document.querySelector(".reader-backdrop");
    if (reader) {
      readerReturn = location.href.split("#")[0];
      isolate(reader);
      reader.querySelector(".reader-panel").focus({ preventScroll: true });
      var doc = reader.querySelector(".doc-body[data-mark]");
      if (!doc) return; // Details has no article.
      if (reader.querySelector(".reader-tools")) {
        mountReaderType(reader);
        mountReaderContents(reader, doc);
      }
      reader._pane = Array.prototype.find.call(scrollPanes(), function (pane) {
        return pane.querySelector(".doc-body").dataset.mark === doc.dataset.mark;
      });
      if (!location.hash) restorePassage(reader, reader._pane ? passageAt(reader._pane) : null);
      else if (reader._book) turnBook(reader, 0);
      reader._initialPosition = readerPosition(reader);
      showProgress(reader);
    } else if (readerReturn) {
      var link = Array.from(document.querySelectorAll("a.reader-link")).find(function (a) { return a.href === readerReturn; });
      readerReturn = "";
      if (link) link.focus({ preventScroll: true });
    }
  }
  document.addEventListener("keydown", function (e) {
    if (e.repeat || (e.key !== "r" && e.key !== "Escape") || shown(palette()) || openOverlay()) return;
    var menu = e.key === "Escape" && document.querySelector(".reader-head :popover-open");
    if (menu) {
      e.preventDefault();
      menu.hidePopover();
      menu.previousElementSibling.focus({ preventScroll: true });
      return;
    }
    var link = document.querySelector(".reader-panel a.reader-close");
    if (bareKey(e, "r")) {
      if (document.querySelector(".meta-backdrop")) return;
      link = link || document.querySelector(".pane.focused a[aria-keyshortcuts='r']");
    } else if (e.key !== "Escape") return;
    if (link) { e.preventDefault(); link.click(); }
  });

  // --- command palette (⌃K) — ADR 0006 §3 -------------------------------
  // htmx loads the results from /palette. Keep keyboard selection local.
  function palette() { return document.getElementById("palette"); }
  function openPalette(trigger) {
    var p = palette();
    if (!p) return;
    hideOverlay(openOverlay());
    p._restoreFocus = dialogOpener(trigger);
    isolate(p);
    p.hidden = false;
    var input = document.getElementById("palette-input");
    if (input) { input.value = ""; input.focus(); }
  }
  function closePalette() {
    var p = palette();
    if (!shown(p)) return;
    p.hidden = true;
    document.getElementById("palette-selection").textContent = "";
    restoreFocus(p);
  }
  function movePaletteSel(delta) {
    var rows = Array.prototype.slice.call(
      document.querySelectorAll("#palette-results a"));
    if (!rows.length) return;
    var cur = document.querySelector("#palette-results a.sel");
    var i = rows.indexOf(cur);
    if (cur) cur.classList.remove("sel");
    // Nothing selected yet: ArrowDown → first row, ArrowUp → last row.
    if (i === -1) i = delta > 0 ? 0 : rows.length - 1;
    else i = (i + delta + rows.length) % rows.length;
    rows[i].classList.add("sel");
    document.getElementById("palette-selection").textContent = rows[i].innerText;
    rows[i].scrollIntoView({ block: "nearest" });
  }
  // The nav "Search" link is a real /search href; with JS it opens the overlay.
  document.addEventListener("click", function (e) {
    var link = e.target.closest && e.target.closest("a.nav-search");
    if (link && palette()) { e.preventDefault(); openPalette(link); }
    if (e.target === palette()) closePalette();
  });
  document.addEventListener("keydown", function (e) {
    if (palette() && (e.ctrlKey || e.metaKey) && (e.key === "k" || e.key === "K")) {
      e.preventDefault();
      var p = palette();
      if (p && p.hidden) openPalette(); else closePalette();
      return;
    }
    var p = palette();
    if (!p || p.hidden) return;
    if (e.key === "Escape") { e.preventDefault(); closePalette(); }
    else if (e.key === "ArrowDown") { e.preventDefault(); movePaletteSel(1); }
    else if (e.key === "ArrowUp") { e.preventDefault(); movePaletteSel(-1); }
    else if (e.key === "Enter") {
      var sel = e.target.id === "palette-input" && document.querySelector("#palette-results a.sel");
      if (sel) { e.preventDefault(); sel.click(); }
    }
  });

  // --- on-demand overlay focus (graph §4, world map §5, universe §6) ----
  // Shared focus handling for the pull-up overlays: move focus into the panel
  // (the role="dialog" element) on open, and restore it on close to whatever
  // had focus — the trigger link for a click, or the active element for a
  // hotkey toggle. Keyboard/screen-reader users land in the dialog and return
  // where they were. The backdrop is the scrim; the panel is the dialog.
  // Hotkeys stay out of text fields.
  function typingIn(e) {
    var tag = (e.target.tagName || "").toLowerCase();
    return tag === "input" || tag === "textarea" || tag === "select" || !!e.target.isContentEditable;
  }
  // bareKey is an unmodified press of key the room may take: not while
  // typing, nor while the palette or an overlay holds the keyboard.
  function bareKey(e, key) {
    if (e.key !== key || e.ctrlKey || e.metaKey || e.altKey || typingIn(e)) return false;
    var p = palette();
    return !(p && !p.hidden) && !openOverlay();
  }
  var calm = window.matchMedia("(prefers-reduced-motion: reduce)");
  var overlayFade = 140; // ms: matches .graph-backdrop.closing in library.css
  // Fading out counts as closed, so a hotkey pressed mid-fade reopens.
  function shown(el) { return !!el && !el.hidden && !el.classList.contains("closing"); }
  var inertBackground = [];
  function releaseBackground() {
    inertBackground.forEach(function (el) { el.inert = false; });
    inertBackground = [];
  }
  // Only the top dialog owns the keyboard. Search and graphs can both
  // open over the server-rendered reader or metadata panel.
  function isolate(el) {
    releaseBackground();
    if (!el) return;
    Array.from(document.body.children).forEach(function (child) {
      if (child !== el && !child.inert && !child.matches("script, style, link")) {
        child.inert = true;
        inertBackground.push(child);
      }
    });
  }
  function restoreFocus(el) {
    isolate(document.querySelector(".reader-backdrop"));
    var r = el._restoreFocus;
    if (r && r.isConnected && r.focus) r.focus({ preventScroll: true });
  }
  // A heading in an earlier pane can have the same id. Only a top-level
  // backdrop can take focus while the rest of the room is inert.
  function graphBackdrop(selector) {
    return document.querySelector("body > .graph-backdrop" + selector);
  }
  function showOverlay(el, restore) {
    if (!el) return;
    var previous = openOverlay();
    var returnTo = previous ? previous._restoreFocus : dialogOpener(restore);
    if (previous && previous !== el) { hideOverlay(previous); finishHide(previous); }
    isolate(el);
    clearTimeout(el._closing); // re-summoned mid-fade: keep it open
    el.classList.remove("closing");
    el._restoreFocus = returnTo;
    el.hidden = false;
    var panel = el.querySelector(".graph-panel") || el;
    panel.setAttribute("tabindex", "-1");
    panel.focus();
    wmDropRects();
    panel.querySelectorAll(".graph-canvas svg").forEach(function (svg) {
      if (wmStates.has(svg)) wmSyncView(svg);
    });
    watchGraph(el);
  }
  function hideOverlay(el) {
    if (!el || el.hidden || el.classList.contains("closing")) return;
    stopGraph();
    stopMotion();
    endPan(false);
    restoreFocus(el);
    if (calm.matches) { finishHide(el); return; }
    el.classList.add("closing");
    el._closing = setTimeout(function () { finishHide(el); }, overlayFade);
  }
  // The fade's end (or a skipped fade): the overlay is gone and says so, for
  // a section that lent it content (the diagram popout).
  function finishHide(el) {
    clearTimeout(el._closing);
    el.hidden = true;
    el.classList.remove("closing");
    el.dispatchEvent(new Event("overlay-hidden", { bubbles: true }));
  }

  // One keyboard scope: Tab stays in the workspace and Escape never also
  // dismisses the reader underneath it. Filter Escape clears its query first.
  document.addEventListener("keydown", function (e) {
    var overlay = openOverlay();
    if (overlay && e.key === "Escape" && !(e.target.matches(".map-filter") && e.target.value)) {
      e.preventDefault(); e.stopPropagation(); hideOverlay(overlay); return;
    }
    if (e.key !== "Tab") return;
    if (!overlay) overlay = shown(palette()) ? palette() :
      document.querySelector(".reader-head :popover-open") || document.querySelector(".reader-panel");
    if (!overlay) return;
    if (document.activeElement.matches(".reader-panel .doc-body [tabindex='-1']")) return;
    if (overlay.matches(".reader-contents") && !overlay.contains(document.activeElement)) {
      e.preventDefault();
      overlay.querySelector("[aria-current]").focus();
      return;
    }
    var stops = Array.from(overlay.querySelectorAll("a[href], button, input, summary, [tabindex]"))
      .filter(function (el) { return el.getAttribute("tabindex") !== "-1" && !el.disabled && el.getClientRects().length; });
    var index = stops.indexOf(document.activeElement);
    if (!stops.length) { e.preventDefault(); return; }
    if (index < 0 || (e.shiftKey ? index === 0 : index === stops.length - 1)) {
      e.preventDefault(); stops[e.shiftKey ? stops.length - 1 : 0].focus();
    }
  }, true);

  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest("[data-graph-action]");
    if (!button) return;
    var overlay = button.closest(".graph-backdrop"), panel = button.closest(".graph-panel");
    if (!overlay || !panel) return;
    var svg = panel.querySelector(zoomable), action = button.dataset.graphAction;
    if (action === "close") { hideOverlay(overlay); return; }
    if (action === "refresh") {
      delete button.dataset.fresh;
      button.textContent = "Refresh";
      loadMap(overlay, true);
      return;
    }
    if (action === "explore") {
      var on = panel.classList.toggle("exploring");
      button.setAttribute("aria-pressed", String(on));
      panel.querySelector(".graph-foot").dataset.idle = on ?
        "Click a neighbour to explore · Use the history above to go back" :
        "Click to read · Shift-click to explore · Scroll to zoom · Drag to pan";
      return;
    }
    if (!svg) return;
    if (action === "fit") resetBox(svg);
    else glideBox(svg, zoomTarget(svg, action === "in" ? wmKeyStep : 1 / wmKeyStep, null));
  });

  // --- live graph (live_graph.go) ---------------------------------------
  // While a graph overlay is open and visible, one stream names each write the
  // reader may see: the matching node pulses, an archived one fades, and a
  // first edition marks Refresh, since placing a new node needs the server.
  var graphStream = null;
  // The drawing's data-drawn is when the server read it, advanced past each
  // write applied, so a (re)connect replays only the writes it lacks.
  function graphDrawing(overlay) { return overlay.querySelector(".graph-canvas [data-drawn]"); }
  function watchGraph(overlay) {
    stopGraph();
    var url = overlay.dataset.liveGraph, drawing = graphDrawing(overlay);
    // A map not loaded yet has no drawing: loadMap watches once it lands.
    if (!url || !drawing || !window.EventSource || document.hidden) return;
    graphStream = new EventSource(url + "?since=" + encodeURIComponent(drawing.dataset.drawn));
    graphStream.addEventListener("write", function (e) { graphWrite(overlay, new URLSearchParams(e.data), e.lastEventId); });
    graphStream.addEventListener("done", stopGraph); // refused: a reconnect would be too
  }
  function stopGraph() {
    if (graphStream) graphStream.close();
    graphStream = null;
  }
  // A hidden tab holds no stream, as hx-sse pauses its own.
  document.addEventListener("visibilitychange", function () {
    var o = openOverlay();
    if (document.hidden || !o) stopGraph();
    else watchGraph(o);
  });
  function graphWrite(overlay, write, at) {
    var drawing = graphDrawing(overlay);
    if (!drawing) return;
    if (+at > +drawing.dataset.drawn) drawing.dataset.drawn = at;
    var world = write.get("world"), path = write.get("path");
    if (drawing.matches(".floor:not(.world-map)")) { // the universe: the world pulses
      var system = drawing.querySelector('[data-world="' + CSS.escape(world) + '"]');
      if (system) pulseNode(system);
      return;
    }
    var nodes = drawing.matches("svg") ? liveNodes(drawing, world, path) : [];
    // An empty world draws a paragraph, not a map, but still names its world.
    if (!nodes.length && write.get("new") && drawing.matches(".world-map, .floor-empty") && drawing.dataset.world === world) markFresh(overlay);
    nodes.forEach(function (node) {
      if (write.get("op") === "archive" && node.getAttribute("data-node") === path) node.classList.add("gone");
      else pulseNode(node); // a folded document pulses the group that holds it
    });
  }
  // The nodes a write lands on. A local graph draws a document once per side
  // it links on, and its neighbours may share a path across worlds; a world
  // map is one world, its folded documents held by groups.
  function liveNodes(svg, world, path) {
    if (svg.matches(".graph")) {
      return Array.prototype.filter.call(svg.querySelectorAll('[data-node="' + CSS.escape(path) + '"]'), function (n) {
        return (n.dataset.world || svg.dataset.world) === world;
      });
    }
    if (svg.dataset.world !== world) return [];
    var st = wmState(svg), node = st.nodes.get(path) || st.nodes.get(st.owners.get(path));
    return node ? [node] : [];
  }
  // A timer, not animationend, ends the pulse: reduced motion runs no animation.
  function pulseNode(node) {
    clearTimeout(node._pulse);
    node.classList.remove("gone");
    if (node.classList.contains("node-pulse")) {
      node.classList.remove("node-pulse");
      node.getBoundingClientRect(); // restart the running animation
    }
    node.classList.add("node-pulse");
    node._pulse = setTimeout(function () { node.classList.remove("node-pulse"); }, 1600);
  }
  function markFresh(overlay) {
    var refresh = overlay.querySelector('[data-graph-action="refresh"]');
    if (!refresh) return;
    refresh.dataset.fresh = (+refresh.dataset.fresh || 0) + 1;
    refresh.textContent = "Refresh · " + refresh.dataset.fresh + " new";
  }

  // --- graph overlay (g) — ADR 0006 §4 ----------------------------------
  // Only intercept the graph permalink on a canvas with an overlay.
  // Following a node's trail link dismisses the overlay on navigation.
  function graphOverlay() { return graphBackdrop("#graph-overlay"); }
  function openGraph(restore) { showOverlay(graphOverlay(), restore); }
  function closeGraph() { hideOverlay(graphOverlay()); }
  document.addEventListener("click", function (e) {
    var link = e.target.closest && e.target.closest("a.graph-open");
    if (link && graphOverlay()) { e.preventDefault(); openGraph(link); return; }
    if (e.target.id === "graph-overlay") closeGraph(); // click outside the panel
  });
  document.addEventListener("keydown", function (e) {
    var g = graphOverlay();
    if (e.key === "Escape" && shown(g)) { e.preventDefault(); closeGraph(); return; }
    if (e.key !== "g" || e.ctrlKey || e.metaKey || e.altKey || typingIn(e)) return;
    var p = palette();
    if ((p && !p.hidden) || !g) return; // not while the palette is open / no graph here
    e.preventDefault();
    shown(g) ? closeGraph() : openGraph();
  });

  // --- graph exploration (shift-click) ---------------------------------
  // Shift-click re-centres the graph on a neighbour (its data-recenter
  // fragment); crumbs or Backspace step back, a plain click opens. The walk
  // lives on the overlay element, so a page swap starts fresh.
  function graphParts() {
    var o = graphOverlay();
    return o && { overlay: o, panel: o.querySelector(".graph-panel"),
      canvas: o.querySelector(".graph-canvas"), title: o.querySelector(".graph-title") };
  }
  function renderCrumbs(g) {
    var walk = g.overlay._walk || [], nav = g.overlay.querySelector(".graph-crumbs");
    g.title.title = g.title.textContent;
    nav.hidden = !walk.length;
    nav.replaceChildren();
    walk.forEach(function (step, i) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "graph-crumb";
      b.textContent = step.title;
      b.dataset.step = i;
      nav.appendChild(b);
      nav.appendChild(document.createTextNode(" \u203a "));
    });
    nav.appendChild(document.createTextNode(g.title.textContent));
    wmDropRects();
    var svg = g.canvas.querySelector("svg.graph");
    if (svg && wmStates.has(svg)) wmSyncView(svg);
  }
  function recentre(node) {
    var g = graphParts();
    if (!g || !window.htmx || g.overlay._loading) return;
    // Keep this view to step back to, minus any hover highlight.
    var keep = g.canvas.cloneNode(true);
    clearHot(keep);
    var original = g.canvas.firstElementChild, svg = g.canvas.querySelector("svg.graph");
    var state = svg && wmState(svg);
    var step = { title: g.title.textContent, html: keep.innerHTML,
      base: state && state.base.slice(), box: state && curBox(svg).slice() };
    g.overlay._loading = true;
    g.canvas.setAttribute("aria-busy", "true");
    loadFragment(node.getAttribute("data-recenter"), g.canvas).then(function () {
      if (g.canvas.firstElementChild === original) throw new Error("graph response was not rendered");
      var walk = g.overlay._walk = g.overlay._walk || [];
      walk.push(step);
      if (walk.length > 40) walk.shift();
      renderCrumbs(g);
    }).catch(function (err) {
      console.warn("graph exploration unavailable:", err);
      g.panel.querySelector(".graph-foot").textContent = "Could not load this neighbourhood. Try again.";
    }).finally(function () {
      g.overlay._loading = false;
      g.canvas.removeAttribute("aria-busy");
    });
  }
  function stepBack(i) {
    var g = graphParts(), walk = g && g.overlay._walk;
    if (!walk || g.overlay._loading || i < 0 || i >= walk.length) return;
    var step = walk[i];
    g.overlay._walk = walk.slice(0, i);
    g.canvas.innerHTML = step.html; // markup this page rendered earlier
    g.title.textContent = step.title;
    var svg = g.canvas.querySelector("svg.graph");
    if (svg && step.base) svg.setAttribute("viewBox", step.base.join(" "));
    renderCrumbs(g);
    hydrateMaps(g.canvas);
    if (svg && step.box) setBox(svg, step.box);
  }
  // A re-centred graph arriving from the server names its centre immediately.
  function graphArrived(svg) {
    var g = graphParts();
    if (!g || !g.canvas.contains(svg)) return;
    var centre = svg.querySelector(".graph-center-label");
    if (centre) g.title.textContent = centre.getAttribute("aria-label") || centre.textContent;
    renderCrumbs(g);
  }
  document.addEventListener("click", function (e) {
    var crumb = e.target.closest && e.target.closest(".graph-crumb");
    if (crumb) { stepBack(+crumb.dataset.step); return; }
    var node = e.target.closest && e.target.closest("#graph-overlay svg a[data-recenter]");
    if (!node || e.metaKey || e.ctrlKey || e.altKey || e.button !== 0) return;
    if (!e.shiftKey && !node.closest(".exploring")) return;
    e.preventDefault(); // shift-click would open a new window
    recentre(node);
  });
  document.addEventListener("keydown", function (e) {
    var g = graphParts();
    if (e.key !== "Backspace" || !g || !shown(g.overlay) || typingIn(e) || !(g.overlay._walk || []).length) return;
    e.preventDefault();
    stepBack(g.overlay._walk.length - 1);
  });

  // htmx queues by source (default: body). Give each fragment its own
  // queue so simultaneous card restores and map switches stay independent.
  function loadFragment(url, target) {
    return window.htmx.ajax("GET", url, { source: target, target: target });
  }

  // --- world-map overlay (m) — ADR 0006 §5 ------------------------------
  // Same overlay chrome as the graph, but lazy: the SVG is htmx-loaded into
  // #map-canvas on summon (the map needs a catalog read, so an unopened map
  // costs nothing). Node clicks are trail links → navigating dismisses it.
  function mapOverlay() { return graphBackdrop("#map-overlay"); }
  function openMap(restore) {
    var m = mapOverlay();
    if (!m) return;
    // A card or document can point outside the focused world. Keep the
    // original shell for the nav and m. Switching worlds replaces the canvas
    // so a late response, filter or camera can never leak into the new map.
    var world = restore && restore.dataset.mapWorld;
    var shell = m._shell || m;
    var url = world ? restore.getAttribute("href") + "?overlay=1" : shell.dataset.mapUrl;
    if (!url) return;
    if (m.dataset.mapUrl !== url) {
      var next = shell.cloneNode(true);
      next._shell = shell;
      next.inert = false;
      next.dataset.mapUrl = url;
      if (world) next.querySelector(".graph-title").textContent = world;
      m.replaceWith(next);
      m = next;
      pendingReveal = "";
    } else if (!m._shell) {
      m._shell = m.cloneNode(true);
    }
    showOverlay(m, restore);
    loadMap(m);
  }
  // Reopening keeps the camera, filter and expanded groups. Refresh is explicit;
  // failed loads remain retryable, and rapid summons share the in-flight request.
  function loadMap(overlay, refresh) {
    var canvas = overlay.querySelector(".graph-canvas");
    if (!window.htmx || overlay._loading || (overlay._loaded && !refresh)) return;
    overlay._loading = true;
    var original = canvas.firstElementChild;
    canvas.removeAttribute("data-error");
    canvas.setAttribute("aria-busy", "true");
    var url = overlay.dataset.mapUrl || overlay.dataset.universeUrl;
    loadFragment(url, canvas).then(function () {
      if (!canvas.isConnected) return;
      if (canvas.firstElementChild === original || !canvas.querySelector("svg, .floor-empty")) {
        throw new Error("graph response was not rendered");
      }
      overlay._loaded = true;
      if (shown(overlay)) watchGraph(overlay); // from the new drawing's stamp
    }).catch(function (err) {
      if (!canvas.isConnected) return;
      console.warn("map unavailable:", err);
      canvas.setAttribute("data-error", "Graph unavailable. Use Refresh to try again.");
      overlay.querySelector(".graph-foot").textContent = "Could not load the graph. Use Refresh to try again.";
    }).finally(function () {
      overlay._loading = false;
      canvas.removeAttribute("aria-busy");
    });
  }
  function closeMap() { hideOverlay(mapOverlay()); }
  document.addEventListener("click", function (e) {
    var link = e.target.closest && e.target.closest("a.map-open");
    if (link && mapOverlay()) { e.preventDefault(); openMap(link); return; }
    if (e.target.id === "map-overlay") closeMap(); // click outside the panel
  });
  document.addEventListener("keydown", function (e) {
    var m = mapOverlay();
    if (e.key === "Escape" && shown(m)) { e.preventDefault(); closeMap(); return; }
    if (e.ctrlKey || e.metaKey || e.altKey || typingIn(e)) return;
    // Zoom keys while a map overlay (world or universe) is up: + / - about
    // the centre, 0 resets.
    var o = openOverlay();
    var svg = o && o.querySelector(".graph-canvas svg");
    if (svg && (e.key === "+" || e.key === "=")) { e.preventDefault(); glideBox(svg, zoomTarget(svg, wmKeyStep, null)); return; }
    if (svg && (e.key === "-" || e.key === "_")) { e.preventDefault(); glideBox(svg, zoomTarget(svg, 1 / wmKeyStep, null)); return; }
    if (svg && e.key === "0") { e.preventDefault(); resetBox(svg); return; }
    if (e.key !== "m") return;
    var p = palette();
    if ((p && !p.hidden) || !m || (!shown(m) && !(m._shell || m).dataset.mapUrl)) return;
    e.preventDefault();
    shown(m) ? closeMap() : openMap();
  });

  // --- universe overlay (§6) --------------------------------------------
  // The floor's full-viewport map pull-up. Same lazy chrome as the world map,
  // summoned by the floor's "view as map" link (a.universe-open) so the universe
  // topology gets real estate as worlds multiply. No summon hotkey — the trigger
  // lives only on the floor pane (the landing). Degrades: with JS off the link
  // is a real ?view=map that renders the map inline on the floor pane.
  function universeOverlay() { return graphBackdrop("#universe-overlay"); }
  function openUniverse(restore) {
    var u = universeOverlay();
    if (!u) return;
    showOverlay(u, restore);
    loadMap(u);
  }
  function closeUniverse() { hideOverlay(universeOverlay()); }
  document.addEventListener("click", function (e) {
    var link = e.target.closest && e.target.closest("a.universe-open");
    if (link && universeOverlay()) { e.preventDefault(); openUniverse(link); return; }
    if (e.target.id === "universe-overlay") closeUniverse(); // click outside the panel
  });
  document.addEventListener("keydown", function (e) {
    var u = universeOverlay();
    if (e.key === "Escape" && shown(u)) { e.preventDefault(); closeUniverse(); return; }
  });

  // --- diagram overlay (mermaid popout) ---------------------------------
  // A rendered diagram is a fixed picture in a 60ch column. Its button moves
  // the SVG (not a clone: mermaid's marker ids must stay unique) into the
  // overlay canvas, where the shared camera gives it zoom and pan; once the
  // overlay has faded, the SVG goes home at fit.
  function diagramOverlay() { return graphBackdrop("#diagram-overlay"); }
  function dressDiagram(holder) {
    var proto = document.getElementById("diagram-pop-proto");
    if (!proto) return;
    holder.querySelector("svg").classList.add("diagram");
    holder.appendChild(proto.content.firstElementChild.cloneNode(true));
  }
  function diagramTitle(holder) {
    var own = holder.querySelector("svg > title"), doc = holder.closest(".doc-body");
    var h1 = doc && doc.querySelector("h1");
    return (own && own.textContent.trim()) || (h1 && h1.textContent.trim()) || "";
  }
  function openDiagram(holder, restore) {
    var el = diagramOverlay(), svg = holder.querySelector("svg"), canvas = el.querySelector(".graph-canvas");
    parkDiagram(canvas);
    el.querySelector(".graph-title").textContent = diagramTitle(holder);
    svg._home = holder;
    canvas.appendChild(svg);
    // Hydrated before the reveal, so focus and the camera's measurement
    // share one layout (showOverlay syncs every hydrated canvas SVG).
    hydrateMaps(canvas);
    showOverlay(el, restore);
  }
  function parkDiagram(canvas) {
    var svg = canvas.querySelector("svg");
    if (!svg) return;
    dehydrate(svg);
    if (svg._home.isConnected) svg._home.prepend(svg); else svg.remove();
    svg._home = null;
  }
  document.addEventListener("overlay-hidden", function (e) {
    if (e.target.id !== "diagram-overlay") return;
    parkDiagram(e.target.querySelector(".graph-canvas"));
    rethemeDiagrams(); // the scheme may have turned while it was out
  });
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest("button.diagram-pop");
    if (button) openDiagram(button.parentElement, button);
  });

  // --- librarian (a) ---------------------------------------------------
  // Keyboard glue for the ask box; the form itself is a real POST that works
  // without any of this. `a` puts the cursor in the ask box when a librarian
  // pane is open, else walks through the nav door (which joins the trail).
  document.addEventListener("keydown", function (e) {
    if (!bareKey(e, "a")) return;
    var box = document.querySelector(".pane .ask-input");
    var door = document.querySelector("a.nav-librarian");
    if (!box && !door) return;
    e.preventDefault();
    box ? box.focus() : door.click();
  });

  // Track every occurrence of a given pane in trail order, including
  // spines. Only carry forward choices for panes still on this trail.
  var paneChoices = new Map();
  function mountPaneChoices() {
    var next = new Map();
    document.querySelectorAll('.canvas > .pane:is([data-kind="u"], [data-kind="v"])').forEach(function (pane, index) {
      var key = pane.dataset.kind + "/" + pane.dataset.key;
      var previous = paneChoices.get(key);
      var state = (previous && previous.shift()) || {};
      var list = pane.querySelector(".worlds"), tools = pane.querySelector(".pulse-tools");
      if (list) state.worlds = mountWorlds(list, index, state.worlds);
      if (tools) state.filter = mountActivity(tools, state.filter);
      if (!next.has(key)) next.set(key, []);
      next.get(key).push(state);
    });
    paneChoices = next;
  }

  // --- world cards ----------------------------------------------------
  // Keep only the choices while the floor stays on the trail. The server
  // supplies fresh, trail-aware links each time the canvas is rebuilt.
  var worldPageSize = 5;
  function mountWorlds(list, index, previous) {
    var selections = new Map();
    list.querySelectorAll(".world-explore").forEach(function (toggle, order) {
      var card = toggle.closest(".world-card"), name = toggle.dataset.world;
      var saved = previous && previous.get(name);
      var state = saved || { open: false, section: "", query: "", page: 0 };
      selections.set(name, state);
      var inside = card.querySelector(".world-inside"), results = inside.querySelector(".world-catalog");
      inside.id = "world-contents-" + index + "-" + order;
      toggle.setAttribute("aria-controls", inside.id);
      function expand(open, restoring) {
        state.open = open;
        toggle.setAttribute("aria-expanded", String(open));
        toggle.firstElementChild.textContent = open ? "Collapse" : "Explore";
        inside.hidden = !open;
        if (open && !results.firstElementChild) loadWorldCard(toggle, inside, state, restoring);
        else if (open) revealWorldCard(card);
      }
      card.onclick = function (e) {
        var button = e.target.closest("button");
        if (!button) return;
        if (button === toggle) expand(!state.open);
        if (button.matches(".world-more, .world-retry")) {
          toggle.focus({ preventScroll: true });
          expand(true);
        }
      };
      card.onkeydown = function (e) {
        if (e.key !== "Escape" || !state.open || e.defaultPrevented || e.isComposing) return;
        e.preventDefault();
        if (e.target.matches("input") && e.target.value) {
          e.target.value = "";
          e.target.dispatchEvent(new Event("input"));
          return;
        }
        expand(false);
        toggle.focus();
      };
      expand(state.open, true);
    });
    return selections;
  }

  // Make room for a newly expanded card without moving another pane,
  // scrolling the masthead away or pushing the collapse control offscreen.
  function revealWorldCard(card) {
    var pane = card.closest("body.pane-scroll .pane");
    if (!pane) return;
    var rect = card.getBoundingClientRect(), view = pane.getBoundingClientRect();
    var move = Math.min(rect.bottom - view.bottom + 8, rect.top - readingEdge(pane) - 10);
    if (rect.top < view.bottom && move > 0) pane.scrollTop += move;
  }

  function loadWorldCard(toggle, inside, state, restoring) {
    if (inside.hasAttribute("aria-busy")) return;
    var target = inside.querySelector(".world-catalog"), note = inside.querySelector(".world-summary");
    var retry = inside.querySelector(".world-retry"), pane = inside.closest(".pane");
    inside.setAttribute("aria-busy", "true");
    retry.hidden = true;
    note.hidden = false;
    note.textContent = "Loading contents…";
    loadFragment(toggle.dataset.contentsUrl, target).then(function () {
      if (!inside.isConnected) return;
      var contents = target.querySelector(".world-contents");
      if (!contents) throw new Error("Missing world contents");
      note.hidden = true;
      browseWorld(contents, state);
      if (!state.open) return;
      if (!restoring) revealWorldCard(inside.closest(".world-card"));
      else if (pane.scrollTop === pane._restoreTop) restorePanePosition(pane);
    }).catch(function () {
      if (!inside.isConnected) return;
      target.replaceChildren();
      note.hidden = false;
      note.textContent = "Couldn’t load this world’s contents.";
      retry.hidden = false;
    }).finally(function () { inside.removeAttribute("aria-busy"); });
  }

  function browseWorld(contents, state) {
    var input = contents.querySelector("input");
    if (!input) return;
    var groups = Array.from(contents.querySelectorAll("[data-section]"));
    var rows = Array.from(contents.querySelectorAll(".world-result"));
    var pages = contents.querySelector(".world-pages"), browse = contents.querySelector(".world-browse");
    var prev = pages.querySelector(".world-prev"), next = pages.querySelector(".world-next");
    // Take the original labels once. A preview's text never changes a match.
    var titles = rows.map(function (row) { return row.textContent.toLowerCase(); });
    if (!groups.some(function (g) { return g.dataset.section === state.section; })) state.section = "";
    input.value = state.query;
    function show() {
      var terms = state.query.trim().toLowerCase().split(/\s+/);
      // Show how many matches each section offers even while one is selected.
      var counts = new Map();
      var matches = rows.filter(function (row, i) {
        if (!terms.every(function (term) { return titles[i].includes(term); })) return false;
        var section = row.dataset.group;
        counts.set(section, (counts.get(section) || 0) + 1);
        counts.set("", (counts.get("") || 0) + 1);
        return !state.section || state.section === section;
      });
      groups.forEach(function (button) {
        var key = button.dataset.section, active = key === state.section;
        button.lastElementChild.textContent = counts.get(key) || 0;
        button.disabled = !!key && !active && !counts.has(key);
        button.setAttribute("aria-pressed", String(active));
        if (!active) return;
        browse.href = button.dataset.open;
        browse.textContent = !state.section ? "Browse all →" : state.section === "/" ? "Open root →" : "Open section →";
      });
      var count = matches.length;
      state.page = Math.max(0, Math.min(state.page, Math.ceil(count / worldPageSize) - 1));
      var first = state.page * worldPageSize, end = Math.min(first + worldPageSize, count);
      var pageRows = new Set(matches.slice(first, end));
      rows.forEach(function (row) {
        var hide = !pageRows.has(row);
        if (row.hidden !== hide) row.hidden = hide;
      });
      contents.querySelector(".world-no-match").hidden = count !== 0;
      pages.hidden = !count;
      pages.querySelector("span").textContent = count > worldPageSize ?
        (first + 1) + "–" + end + " of " + count : count + (count === 1 ? " document" : " documents");
      prev.hidden = next.hidden = count <= worldPageSize;
      prev.disabled = first === 0;
      next.disabled = end === count;
    }
    input.oninput = function () { state.query = input.value; state.page = 0; show(); };
    contents.onclick = function (e) {
      var button = e.target.closest("button");
      if (!button) return;
      if (button === prev || button === next) {
        state.page += button === next ? 1 : -1;
      } else {
        state.page = 0;
        state.section = button.dataset.section || "";
        if (button.closest(".world-no-match")) {
          state.query = input.value = "";
          input.focus();
        }
      }
      show();
      if (button.disabled) (button === prev ? next : prev).focus({ preventScroll: true });
    };
    show();
    var selected = groups.find(function (button) { return button.getAttribute("aria-pressed") === "true"; });
    if (selected) {
      var list = selected.parentElement;
      list.scrollTop += Math.max(0, selected.getBoundingClientRect().bottom - list.getBoundingClientRect().bottom);
    }
  }

  // --- activity (v) ----------------------------------------------------
  // Keep the filter while opening a document beside Activity. It can contain
  // a person's email, so it lives only in memory while this pane is here.
  function filterActivity(section) {
    var tools = section.querySelector(".pulse-tools");
    var filter = section._activityFilter;
    if (!tools || !filter) return;
    var terms = filter.query.toLowerCase().trim().split(/\s+/);
    var kind = filter.kind, by = filter.by;
    var person = tools.querySelector(".pulse-person-filter");
    person.hidden = !by;
    person.querySelector("bdi").textContent = filter.name;
    tools.querySelector(".pulse-search").hidden = !!by;
    var rows = section.querySelectorAll(".pulse-entry"), matches = 0;
    var counts = Object.create(null);
    counts[""] = 0;
    rows.forEach(function (row) {
      var op = row.dataset.op;
      var found;
      if (by) {
        var credit = row.querySelector('[data-activity-by="' + by + '"] bdi');
        found = credit && credit.textContent === filter.name;
      } else {
        // A preview may have arrived since the last search. Never match its prose.
        var title = row.querySelector(".preview-host > a, .pulse-gone").textContent;
        var text = [title, row.dataset.path, row.querySelector(".pulse-credit").textContent,
          row.querySelector(".pulse-what").textContent].join(" ").toLowerCase();
        found = terms.every(function (term) { return text.includes(term); });
      }
      counts[op] = (counts[op] || 0) + Number(found);
      if (found) counts[""]++;
      row.hidden = !found || (kind !== "" && op !== kind);
      if (!row.hidden) matches++;
    });
    section.querySelectorAll(".pulse-day").forEach(function (day) {
      day.hidden = !day.querySelector(".pulse-entry:not([hidden])");
    });
    tools.querySelectorAll("[data-activity-filter]").forEach(function (button) {
      var op = button.dataset.activityFilter;
      button.setAttribute("aria-pressed", String(op === kind));
      button.hidden = op !== kind && counts[op] === undefined;
      button.querySelector("span").textContent = counts[op] || 0;
    });
    tools.hidden = !rows.length && !by && !kind && !filter.query;
    section.querySelector(".pulse-empty").hidden = !rows.length || matches > 0;
  }

  function mountActivity(tools, saved) {
    var filter = saved || { kind: "", query: "", by: "", name: "" };
    var section = tools.closest(".pulse");
    section._activityFilter = filter;
    var input = section.querySelector(".pulse-search input");
    // Start a deliberate search at its first match. A live refresh leaves
    // the reader's scroll position alone.
    function applyFilter() {
      filterActivity(section);
      section.closest(".pane").scrollTop = 0;
    }
    input.value = filter.query;
    input.oninput = function () {
      filter.query = input.value;
      applyFilter();
    };
    section.onclick = function (e) {
      var button = e.target.closest("[data-activity-filter], [data-activity-by], .pulse-person-filter, .pulse-empty button");
      if (!button) return;
      if (button.hasAttribute("data-activity-filter")) {
        filter.kind = button.dataset.activityFilter;
        applyFilter();
        return;
      }
      if (button.closest(".pulse-empty")) filter.kind = "";
      filter.by = button.dataset.activityBy || "";
      filter.name = filter.by ? button.querySelector("bdi").textContent : "";
      filter.query = input.value = "";
      applyFilter();
      (filter.by ? tools.querySelector(".pulse-person-filter") : input).focus();
    };
    filterActivity(section);
    return filter;
  }

  // The list is replaced as a unit. A keyboard reader's link can move
  // down a row as new work arrives. Follow the document, never the index.
  document.addEventListener("htmx:sse:before:message", function (e) {
    if (!e.target.matches(".pulse") || e.detail.message.event) return;
    var active = document.activeElement;
    e.target._pulseFocus = e.target.contains(active) && active.closest(".pulse-entry") ? active : null;
  });
  function restorePulseFocus(section) {
    var previous = section._pulseFocus;
    section._pulseFocus = null;
    if (!previous || document.activeElement !== document.body) return;
    var path = previous.closest(".pulse-entry").dataset.path;
    var row = Array.from(section.querySelectorAll(".pulse-entry:not([hidden])")).find(function (entry) {
      return entry.dataset.path === path;
    });
    if (!row) return;
    var target = Array.from(row.querySelectorAll("a, button")).find(function (el) {
      return el.href ? el.href === previous.href :
        el.dataset.activityBy === previous.dataset.activityBy && el.textContent === previous.textContent;
    }) || row.querySelector(".pulse-title a");
    if (target) target.focus({ preventScroll: true });
  }
  function pulseStatus(e) {
    var section = e.target;
    if (!section.matches || !section.matches(".pulse:not(.presence)")) return;
    var state = section.querySelector(".pulse-state");
    if (!state) return;
    var live = e.type === "htmx:sse:after:message" && !e.detail.message.event;
    state.hidden = false;
    state.toggleAttribute("data-live", live);
    state.textContent = live ? "Live" : e.type === "htmx:sse:error" ? "Reconnecting" : "Offline";
    if (live) {
      filterActivity(section);
      restorePulseFocus(section);
    }
  }
  document.addEventListener("htmx:sse:after:message", pulseStatus);
  document.addEventListener("htmx:sse:error", pulseStatus);
  document.addEventListener("htmx:sse:close", pulseStatus);

  // Walks through the nav door, which opens the activity pane beside the
  // focus; the door is a real link, so this is only the key.
  document.addEventListener("keydown", function (e) {
    if (!bareKey(e, "v")) return;
    var door = document.querySelector("a.nav-activity");
    if (!door) return;
    e.preventDefault();
    door.click();
  });
  var askDraft = "";
  var conversationSize;
  function mountLibrarian() {
    if (conversationSize) conversationSize.disconnect();
    var box = document.querySelector(".ask-input");
    if (!box) {
      if (!document.querySelector('.canvas > .spine[data-kind="a"]')) askDraft = "";
      return;
    }
    if (askDraft) {
      box.value = askDraft;
      sizeQuestion(box);
    }
    askDraft = "";

    // In the reversed column scrollTop is zero at the latest line and
    // negative above it. Only offer a jump to something out of view.
    var transcript = document.getElementById("librarian-transcript");
    var entries = document.getElementById("librarian-exchanges");
    watchReadingPaths(entries);
    var jump = box.closest(".pane").querySelector(".ask-jump");
    function updateJump() {
      var last = entries.lastElementChild, label = "";
      if (last && transcript.clientHeight && transcript.scrollHeight > transcript.clientHeight + 1) {
        var view = transcript.getBoundingClientRect();
        var top = last.querySelector(".ask-q").getBoundingClientRect().top;
        if (transcript.scrollTop < -1) {
          label = top < view.bottom && last.querySelector(".ask-sources:not([hidden])") ? "Sources ↓" : "Latest ↓";
        } else if (top < view.top - 1) label = "↑ Question";
      }
      if (jump.textContent !== label) {
        jump.textContent = label;
        jump.hidden = !label;
      }
    }
    jump.addEventListener("click", function () {
      if (transcript.scrollTop < -1) transcript.scrollTop = 0;
      else transcript.scrollTop += entries.lastElementChild.getBoundingClientRect().top - transcript.getBoundingClientRect().top;
    });
    // Unfolding a trace grows the column upward. Keep its summary under
    // the reader's pointer, even in the middle of an older exchange.
    transcript.addEventListener("click", function (e) {
      var summary = e.target.closest(".ask-steps summary");
      if (!summary) return;
      var before = summary.getBoundingClientRect().top;
      requestAnimationFrame(function () {
        if (summary.isConnected) transcript.scrollTop += summary.getBoundingClientRect().top - before;
      });
    });
    transcript.addEventListener("scroll", updateJump, { passive: true });
    // In WebKit the header button can itself resize the transcript by a
    // fraction of a line. Make that change outside the resize delivery.
    conversationSize = new ResizeObserver(function () { requestAnimationFrame(updateJump); });
    conversationSize.observe(transcript);
    conversationSize.observe(entries);
  }
  function sizeQuestion(box) {
    // maxlength counts UTF-16 code units. The server's limit is in bytes.
    var question = box.value.trim();
    box.setCustomValidity(new TextEncoder().encode(question).length > box.maxLength
      ? "Shorten your question to fit within 4 KB." : box.value && !question ? "Enter a question." : "");
    if (!CSS.supports("field-sizing", "content")) {
      box.style.height = "auto";
      box.style.height = box.scrollHeight + "px";
    }
  }
  document.addEventListener("input", function (e) {
    if (e.target.matches && e.target.matches(".ask-input")) sizeQuestion(e.target);
  });
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest(".ask-reuse");
    if (!button) return;
    var box = button.closest(".librarian").querySelector(".ask-input");
    if (box.value) return;
    box.value = button.closest(".ask-question").querySelector(".ask-q").textContent;
    sizeQuestion(box);
    box.focus();
  });
  // Enter asks, Shift+Enter breaks the line; nothing is sent while an answer
  // is still streaming (the server would refuse it as busy anyway).
  document.addEventListener("keydown", function (e) {
    var box = e.target;
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || !box.matches || !box.matches("textarea.ask-input")) return;
    e.preventDefault();
    var form = box.form, room = form && form.closest(".librarian");
    if (!box.value.trim() || (room && room.querySelector(".ask-live"))) return;
    form.requestSubmit(form.querySelector(".ask-send"));
  });
  // htmx also fires after:swap for swap:none. Only consume the submitted
  // question when its exchange lands, keeping edits made during the POST.
  document.addEventListener("htmx:after:swap", function (e) {
    var source = e.target;
    if (!source.matches || !source.matches(".ask-form, .exchange-live")) return;
    var room = source.closest(".librarian");
    if (!room) return;
    var busy = !!room.querySelector(".ask-live");
    room.querySelector(".ask-send").disabled = busy;
    if (!source.matches(".ask-form") || !busy) return;
    var ctx = e.detail.ctx;
    if (!ctx.response.raw.ok || ctx.swap === "none") return;
    var box = source.querySelector(".ask-input");
    if (box.value === ctx.request.body.get("question")) box.value = "";
    box.placeholder = "Ask a follow-up…";
    sizeQuestion(box);
    room.querySelector("#librarian-transcript").scrollTop = 0;
    box.focus({ preventScroll: true });
  });

  // --- the librarian's reading path -------------------------------------
  // Draw only the structured calls on this answer. The text trace remains
  // the transcript, including notices that have no place in the drawing.
  var pathTools = {
    question: ["Question", "M-4-3a4 4 0 1 1 6 3C0 1 0 2 0 3M0 7v.2"],
    worlds: ["Worlds", "M-8 0a8 8 0 1 0 16 0a8 8 0 1 0-16 0M-8 0H8M0-8Q-8 0 0 8Q8 0 0-8"],
    map: ["World map", "M-8-5l5-3 6 3 5-3V5L3 8l-6-3-5 3ZM-3-8V5M3-5V8"],
    lookup: ["Catalog", "M-8-7v14M-4-7V7M0-7V7M3-7 8 6"],
    find: ["Find", "M-8-2a6 6 0 1 0 12 0a6 6 0 1 0-12 0M2 2l6 6"],
    links: ["Links", "M-6-2a2 2 0 1 0 0 4a2 2 0 1 0 0-4M6-8a2 2 0 1 0 0 4a2 2 0 1 0 0-4M6 4a2 2 0 1 0 0 4a2 2 0 1 0 0-4M-4 0Q0 0 4-6M-4 0Q0 0 4 6"],
    open: ["Open", "M-6-8h8l4 4V8H-6ZM2-8v4h4M-3 0h6M-3 4h5"],
    versions: ["Editions", "M-7-1a7 7 0 1 1 1 5M-8-6v5h5M0-4v4l3 2"],
    recent: ["Recent", "M-8 0a8 8 0 1 0 16 0a8 8 0 1 0-16 0M0-5v5l3 2"]
  };
  function readingPath(entry) {
    var reads = new Map(), confirmed = new Set(), failed = new Set(), rounds = new Map(), cited = 0;
    entry.querySelectorAll(".ask-sources [data-read]").forEach(function (source) {
      reads.set(source.dataset.read, source.dataset);
      if (source.dataset.readStep) confirmed.add(source.dataset.readStep);
      if (source.hasAttribute("data-cited")) cited++;
    });
    var trace = entry.querySelector(".ask-trace"), worlds = new Set();
    if (trace) Array.from(trace.children).forEach(function (li, i) {
      var d = li.dataset;
      if (d.failed) failed.add(d.failed);
      if (li.hasAttribute("data-opened")) confirmed.add(String(i + 1));
      if (!d.round || !Object.hasOwn(pathTools, d.visit) || d.visit === "question") return;
      if (d.ref) worlds.add(d.ref.split("/")[0]);
      if (!rounds.has(d.round)) rounds.set(d.round, []);
      rounds.get(d.round).push({ id: String(i + 1), from: d.from, tool: d.visit, ref: d.ref, subject: d.subject,
        trace: li.textContent, link: li.querySelector("a") });
    });
    var live = !!entry.querySelector(".ask-live");
    var root = { id: "0", tool: "question", trace: entry.querySelector(".ask-q").textContent };
    var cols = [[root]].concat(Array.from(rounds.values()));
    cols.forEach(function (col) {
      col.forEach(function (n) {
        n.failed = failed.has(n.id);
        n.detail = n.subject || (n.ref && (worlds.size > 1 && n.link ? n.link.textContent : n.ref.slice(n.ref.indexOf("/"))));
        var read = n.tool === "open" && confirmed.has(n.id) && !n.failed && reads.get(n.ref);
        n.read = !!read;
        n.cited = read && read.cited !== undefined;
        n.title = read ? read.title : n.tool === "open" && n.ref ?
          n.ref.split("/").pop().replace(/\.md$/, "") : pathTools[n.tool][0];
        if (read && !live && n.link) n.href = n.link.getAttribute("href");
      });
    });
    return { cols: cols, live: live, reads: reads.size, cited: cited, question: root.trace };
  }

  function pathElement(parent, tag, attrs, text) {
    var el = document.createElementNS("http://www.w3.org/2000/svg", tag);
    Object.keys(attrs).forEach(function (key) { el.setAttribute(key, attrs[key]); });
    if (text) el.textContent = text;
    if (parent) parent.appendChild(el);
    return el;
  }
  // Measure in drawing units. Titles can span two lines in the graph,
  // and the trace and accessible name always retain the uncut text.
  function pathLabels(full, dx) {
    var pen = document.createElement("canvas").getContext("2d");
    var fonts = getComputedStyle(document.body);
    if (pen) pen.font = (full ? "580 16px " : "560 13px ") + fonts.getPropertyValue(full ? "--font-graph" : "--font-ui").trim();
    function measure(label) { return pen ? pen.measureText(label).width : label.length * 9; }
    var width = full ? 190 : dx - 10;
    function fit(text, wrap) {
      if (measure(text) <= width) return [text];
      var head = "", rest = Array.from(text);
      while (rest.length && measure(head + rest[0] + "…") <= width) head += rest.shift();
      if (!wrap) return [head.trimEnd() + "…"];
      var split = head.lastIndexOf(" ");
      if (split > head.length / 2) head = head.slice(0, split);
      return [head].concat(fit(text.slice(head.length).trimStart(), false));
    }
    return function (a, n) {
      var title = n.title;
      if (!full && measure(title) > width) {
        title = title.split(": ")[0] || title;
        if (n.ref && measure(title) > width) title = n.ref.split("/").pop().replace(/\.md$/, "") || title;
      }
      var lines = fit(title, full);
      lines.forEach(function (line, j) {
        pathElement(a, "text", { class: "visit-name", y: full ? 46 + j * 19 : 33, "text-anchor": "middle" }, line);
      });
      if (!full) return;
      if (n.detail) pathElement(a, "text", { class: "visit-detail", y: 46 + lines.length * 19, "text-anchor": "middle" }, fit(n.detail, false)[0]);
    };
  }
  // Keep a big batch legible in the pane. A group gets a solid incoming
  // line only when all of its members came from the same result.
  function compactRound(col) {
    if (col.length <= 3) return col;
    var group = col.slice(1, -1), first = group[0];
    var same = group.every(function (n) { return n.from === first.from; });
    return [col[0], { id: "more-" + first.id, group: group, from: same ? first.from : "0",
      title: "+" + group.length + " more", trace: "Expand to see all steps" }, col[col.length - 1]];
  }
  function pathCurve(x1, y1, x2, y2) {
    var mid = (x1 + x2) / 2;
    return "C" + mid + " " + y1 + " " + mid + " " + y2 + " " + x2 + " " + y2;
  }
  // Each column is a single round. A solid curve is an address match,
  // never an inference from call order or from the wording of the answer.
  function drawReadingPath(model, available) {
    var full = available === undefined;
    var cols = full ? model.cols : model.cols.map(compactRound);
    var count = full ? cols.length : Math.min(cols.length, Math.max(1, Math.floor(available / 84)));
    var dx = full ? 220 : Math.min(132, Math.max(84, Math.floor(available / count)));
    var dy = full ? 158 : 78, folded = new Map();
    var svg = pathElement(null, "svg", { class: full ? "graph path-drawing" : "path-drawing" });
    var byID = new Map(), top = 0, bottom = 0;
    cols.forEach(function (col, i) {
      col.forEach(function (n, j) {
        n.x = i * dx;
        n.y = (j - (col.length - 1) / 2) * dy;
        top = Math.min(top, n.y);
        bottom = Math.max(bottom, n.y);
        var prior = n.from !== "0" && (byID.get(n.from) || folded.get(n.from)), prev = cols[i - 1];
        if (prev) {
          // An unmatched call after a fan-out starts between columns.
          // Choosing a sibling as its parent would invent a dependency.
          var a = prior || (prev.length === 1 ? prev[0] : { x: n.x - dx / 2, y: 0, id: "" });
          var d = "M" + a.x + " " + a.y;
          if (n.x - a.x > dx) {
            // Skipped columns need a clear route around their labels.
            var between = cols.slice(a.x / dx + 1, i);
            var rows = Math.max.apply(null, between.map(function (c) { return c.length; }));
            var extent = (rows - 1) * dy / 2;
            var lane = n.y > 0 ? extent + (full ? 105 : 48) : -extent - (full ? 52 : 30);
            top = Math.min(top, lane);
            bottom = Math.max(bottom, lane);
            d += pathCurve(a.x, a.y, a.x + dx, lane) + "H" + (n.x - dx) + pathCurve(n.x - dx, lane, n.x, n.y);
          } else d += pathCurve(a.x, a.y, n.x, n.y);
          pathElement(svg, "path", { class: "graph-edge " + (prior ? "path-result" : "path-sequence"),
            "data-from": a.id, "data-to": n.id, d: d });
        }
      });
      col.forEach(function (n) {
        byID.set(n.id, n);
        if (n.group) n.group.forEach(function (member) { folded.set(member.id, n); });
      });
    });
    var width = Math.max(cols.length * dx, full ? 960 : 0);
    var height = Math.max(bottom - top + dy, full ? 400 : 0);
    svg.setAttribute("viewBox", [(cols.length - 1) * dx / 2 - width / 2, (top + bottom - height) / 2 + (full ? 24 : 9), width, height].join(" "));
    if (!full) {
      svg.setAttribute("width", width);
      svg.setAttribute("height", height);
    }
    var nameVisit = pathLabels(full, dx);
    byID.forEach(function (n) {
      var state = n.group ? "bundle" : n.failed ? "failed" : n.cited ? "cited" : n.tool === "question" ? "origin" :
        model.live && n.x === (cols.length - 1) * dx ? "latest" : "visited";
      var a = pathElement(svg, full && n.href ? "a" : "g", { "data-node": n.id, class: "visit " + state + (n.read ? " read" : ""),
        transform: "translate(" + n.x + " " + n.y + ")" });
      var label = (n.failed ? pathTools[n.tool][0] + " failed" : n.title) + " — " + n.trace + (n.cited ? " — Cited" : "");
      if (full) {
        var parent = n.from !== "0" && byID.get(n.from);
        a.setAttribute("aria-label", label + (parent ? ". Address returned by " + parent.title : ""));
        if (n.href) a.setAttribute("href", n.href);
        else { a.setAttribute("tabindex", "0"); a.setAttribute("role", "img"); }
      }
      pathElement(a, "title", {}, label);
      var r = full ? 21 : 15;
      if (n.cited || state === "latest") pathElement(a, "circle", { class: "visit-ring", r: r + 4 });
      pathElement(a, "circle", { class: "visit-disc", r: r });
      pathElement(a, "path", { class: "visit-icon", transform: full ? "scale(1.15)" : "scale(.84)",
        d: n.group ? "M-6 0h.1M0 0h.1M6 0h.1" : n.failed ? "M-5-5 5 5M5-5-5 5" : pathTools[n.tool][1] });
      nameVisit(a, n);
    });
    return svg;
  }
  // Follow the selected branch both ways. Going up never turns back
  // down into a sibling just because it came from the same search.
  function readingBranch(svg, id) {
    var index = wmState(svg).lines, nodes = new Set([id]), lines = [];
    function follow(at, direction) {
      (index.get(at) || []).forEach(function (edge) {
        var next = edge.dataset[direction];
        if (next === at || nodes.has(next)) return;
        lines.push(edge);
        if (!next) return;
        nodes.add(next);
        follow(next, direction);
      });
    }
    follow(id, "from");
    follow(id, "to");
    return { nodes: nodes, lines: lines };
  }
  // The expanded drawing uses the room's graph camera. Follow new rounds
  // until the reader pans or zooms, then respect their position.
  function expandReadingPath(el, model) {
    var canvas = el.querySelector(".graph-canvas"), old = canvas.querySelector("svg");
    var state = old && wmState(old), box = state && state.box;
    var focused = old && old.contains(document.activeElement) && document.activeElement.dataset.node;
    if (old) dehydrate(old);
    var svg = drawReadingPath(model);
    canvas.replaceChildren(svg);
    el.querySelector(".graph-title").textContent = model.question;
    var docs = model.reads + (model.reads === 1 ? " document" : " documents");
    var count = model.live ? (model.reads ? docs + " read" : "Searching…") : docs + (model.cited ? " · " + model.cited + " cited" : "");
    var status = el.querySelector(".path-count"), key = el.querySelector(".path-marker");
    if (status.textContent !== count) status.textContent = count;
    key.hidden = !model.live && !model.cited;
    key.classList.toggle("current", model.live);
    key.textContent = model.live ? "Latest round" : "Cited document";
    el.querySelector(".graph-foot").replaceChildren();
    hydrateMaps(canvas);
    if (box && box.some(function (n, i) { return n !== state.base[i]; })) {
      // This swap already runs in the frame. Waiting for the next one
      // would flash the fitted graph between two zoomed drawings.
      var camera = wmState(svg);
      camera.box = box;
      paintBox(svg, camera);
    }
    if (focused && wmState(svg).nodes.has(focused)) wmState(svg).nodes.get(focused).focus({ preventScroll: true });
  }
  function readingPathOverlay() { return graphBackdrop(".reading-path"); }
  function updateReadingPath(entry) {
    var button = entry.querySelector(".ask-path-open");
    if (!button) return;
    var model = readingPath(entry), view = entry.querySelector(".ask-path-view");
    button.hidden = model.cols.length === 1;
    view.hidden = button.hidden || !model.live;
    view.replaceChildren();
    if (!view.hidden) {
      view.appendChild(drawReadingPath(model, view.clientWidth));
      view.scrollLeft = view.scrollWidth;
    }
    var el = readingPathOverlay();
    if (!shown(el) || el._restoreFocus !== button) return;
    if (!button.hidden) expandReadingPath(el, model);
    else if (!model.live) hideOverlay(el);
  }
  function watchReadingPaths(entries) {
    entries.querySelectorAll(".exchange").forEach(updateReadingPath);
    var frame;
    // Trace and read partials arrive separately. Batch siblings in one
    // paint and ignore the many swaps of the answer's text.
    new MutationObserver(function (changes) {
      if (frame || !changes.some(function (m) {
        return m.target.matches(".ask-trace, .ask-sources, .ask-work, .exchange-live");
      })) return;
      frame = requestAnimationFrame(function () {
        frame = 0;
        if (entries.isConnected && entries.lastElementChild) updateReadingPath(entries.lastElementChild);
      });
    }).observe(entries, { childList: true, subtree: true });
  }
  document.addEventListener("click", function (e) {
    var target = e.target.closest && e.target.closest(".ask-path-open, .ask-path-view");
    if (!target) return;
    var entry = target.closest(".exchange"), el = readingPathOverlay();
    var button = entry.querySelector(".ask-path-open");
    if (!el || button.hidden) return;
    showOverlay(el, button);
    expandReadingPath(el, readingPath(entry));
  });
  document.addEventListener("overlay-hidden", function (e) {
    if (e.target !== readingPathOverlay()) return;
    var canvas = e.target.querySelector(".graph-canvas");
    if (canvas.firstElementChild) dehydrate(canvas.firstElementChild);
    canvas.replaceChildren();
  });

  // --- node-hover highlight (map + graph) ------------------------------
  // The graph highlights connected nodes in place. On a large world map,
  // per-node fades repainted the whole overlay every frame, so we lift
  // the highlighted nodes into a second SVG and dim the rest together.
  var wmHoverHold = 350, wmHoverSwitch = 90; // ms: leave hold-off, node-switch settle
  var wmDragSlop = 4;                        // px before a press becomes a pan
  var wmCrowd = 40;                          // hot axons past this stop pulsing
  var wmZoomMin = 0.5, wmZoomMax = 8, wmLabelZoomOn = 1.8, wmLabelZoomOff = 1.5;
  var wmWheelRate = 0.0028, wmPinchRate = 0.01, wmWheelClamp = 60, wmKeyStep = 0.7;

  // Per-SVG interaction state, keyed weakly so a swapped-out map takes its
  // state with it. Built once per SVG: lines indexed by endpoint, nodes by
  // path, pre-lowercased search text, the base viewBox, the focus layers.
  var wmStates = new WeakMap();
  function wmState(svg) {
    var st = wmStates.get(svg);
    if (st) return st;
    var v = svg.viewBox.baseVal;
    st = { base: [v.x, v.y, v.width, v.height], box: null, pending: null, rect: null,
      hot: "", query: "", matches: [], matchNodes: [], sel: 0, live: null,
      lines: new Map(), nodes: new Map(), owners: new Map(), search: [],
      stage: null, dim: null, focus: null };
    svg.querySelectorAll("path[data-from]").forEach(function (l) {
      [l.getAttribute("data-from"), l.getAttribute("data-to")].forEach(function (k) {
        if (!st.lines.has(k)) st.lines.set(k, []);
        st.lines.get(k).push(l);
      });
    });
    svg.querySelectorAll("[data-node]").forEach(function (a) {
      var path = a.getAttribute("data-node"), t = a.querySelector("title");
      st.nodes.set(path, a);
      if (a.matches("a[href]")) st.search.push({ path: path, node: path, text: (t ? t.textContent : path).toLowerCase() });
    });
    // Documents folded into an aggregate: searchable, surfaced through the
    // node that holds them (the server's undrawn .wm-members index).
    svg.querySelectorAll(".wm-members [data-path]").forEach(function (m) {
      var path = m.getAttribute("data-path"), owner = m.parentNode.getAttribute("data-owner");
      if (!st.nodes.has(owner)) return;
      st.owners.set(path, owner);
      st.search.push({ path: path, node: owner, title: m.textContent,
        text: (m.textContent + " \u2014 " + path).toLowerCase() });
    });
    wmStates.set(svg, st);
    return st;
  }
  function incident(svg, p) {
    if (svg.classList.contains("path-drawing")) return readingBranch(svg, p);
    var lines = wmState(svg).lines.get(p) || [], lift = new Set([p]);
    lines.forEach(function (l) { lift.add(l.getAttribute("data-from")); lift.add(l.getAttribute("data-to")); });
    return { nodes: lift, lines: lines };
  }
  // The world map's stage: a wrapper holding the map, the scrim and the focus
  // SVG, built once on first use.
  function wmStageOf(svg) {
    var st = wmState(svg);
    if (st.stage) return st;
    st.stage = document.createElement("div");
    st.stage.className = "wm-stage";
    svg.parentNode.insertBefore(st.stage, svg);
    st.stage.appendChild(svg);
    st.dim = st.stage.appendChild(document.createElement("div"));
    st.dim.className = "wm-dim";
    st.focus = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    st.focus.setAttribute("class", svg.getAttribute("class") + " wm-focus");
    st.focus.setAttribute("viewBox", svg.getAttribute("viewBox"));
    st.focus.setAttribute("aria-hidden", "true");
    if (st.k) st.focus.style.setProperty("--wm-k", st.k.toFixed(4));
    st.stage.appendChild(st.focus);
    st.rect = null; // reparented: re-measure on the next gesture
    return st;
  }
  // One renderer for hover and filter: the lifted set is the hot node's
  // neighbourhood while there is one, else the filter matches, else nothing.
  function wmRender(svg) {
    if (svg.classList.contains("graph")) { renderLocalGraph(svg); return; }
    var st = wmStageOf(svg), lift = null, lines = [], inc = null;
    if (st.hot) {
      inc = incident(svg, st.hot);
      lift = inc.nodes; lines = inc.lines;
    } else if (st.query) {
      lift = new Set(st.matchNodes);
    }
    var sel = st.query && st.matches.length ? st.matches[st.sel].node : "";
    wmLive(svg, st, inc);
    st.focus.replaceChildren();
    st.stage.classList.toggle("wm-lit", !!lift);
    st.focus.classList.toggle("wm-crowd", lines.length > wmCrowd);
    if (!lift) return;
    var frag = document.createDocumentFragment();
    lines.forEach(function (l) { var c = l.cloneNode(true); c.classList.add("edge-hot"); frag.appendChild(c); });
    lift.forEach(function (path) {
      var a = st.nodes.get(path);
      if (!a) return;
      var c = a.cloneNode(true);
      c.classList.add("node-hot");
      if (path === sel) c.classList.add("wm-sel");
      // A lifted node always names itself, even where its label was culled.
      c.querySelectorAll(".wm-cull").forEach(function (t) { t.classList.remove("wm-cull"); });
      // A clone is paint only: no link, no tab stop, so it never takes focus
      // or re-enters the hover handler. The original underneath stays live.
      c.removeAttribute("href");
      c.setAttribute("tabindex", "-1");
      frag.appendChild(c);
    });
    st.focus.appendChild(frag);
  }
  // While a filter is set, only what is lifted (matches, plus a hovered
  // match's neighbours) answers the pointer and Tab; the scrim is paint only.
  // A hover touches only the nodes whose state changed.
  function wmLive(svg, st, inc) {
    var live = null, was = st.live;
    if (st.query) {
      live = new Set(st.matchNodes);
      if (inc) inc.nodes.forEach(function (p) { live.add(p); });
    }
    st.live = live;
    if (!live && !was) return;
    svg.classList.toggle("wm-filtering", !!live);
    var set = function (path, on) {
      var a = st.nodes.get(path);
      if (!a) return;
      a.classList.toggle("wm-live", !!live && on);
      if (on) a.removeAttribute("tabindex"); else a.setAttribute("tabindex", "-1");
    };
    if (!was || !live) {
      st.nodes.forEach(function (a, path) { set(path, !live || live.has(path)); });
      return;
    }
    was.forEach(function (p) { if (!live.has(p)) set(p, false); });
    live.forEach(function (p) { if (!was.has(p)) set(p, true); });
  }
  // The overlay's reading line: the hovered node, else the filter's chosen
  // match, with its reach. The full title rides in the node's <title>
  // ("name — where").
  function wmFoot(svg) {
    var panel = svg.closest(".graph-panel"), foot = panel && panel.querySelector(".graph-foot");
    if (!foot) return;
    foot.replaceChildren();
    var st = wmState(svg);
    if (st.query && !st.matches.length) {
      foot.textContent = "Nothing matches \u201c" + st.query + "\u201d.";
      return;
    }
    var m = st.query && !st.hot ? st.matches[st.sel] : null;
    var p = st.hot || (m ? m.node : "");
    if (!p) return;
    var add = function (tag, text) {
      var el = document.createElement(tag);
      el.textContent = text;
      foot.appendChild(el);
    };
    var pick = m ? (st.sel + 1) + " of " + st.matches.length + " \u00b7 \u2191\u2193 choose \u00b7 \u21b5 " : "";
    var parts = nodeName(st, p);
    if (m && m.node !== m.path) {
      // Folded into an aggregate: name the document and the node holding it.
      add("b", m.title);
      add("span", m.path);
      add("span", "in " + parts[0]);
      add("span", pick + "show on map");
      return;
    }
    add("b", parts[0]);
    if (parts.length > 1) add("span", parts.slice(1).join(" \u2014 "));
    if (svg.classList.contains("path-drawing")) return;
    var n = (st.lines.get(p) || []).length;
    add("span", n === 1 ? "1 link" : n + " links");
    if (m) add("span", pick + "open");
  }
  // A drawn node's <title> split into its name and where it lives.
  function nodeName(st, p) {
    var node = st.nodes.get(p), t = node && node.querySelector("title");
    return (t ? t.textContent : p).split(" \u2014 ");
  }
  function clearHot(root) {
    root.querySelectorAll(".edge-hot, .node-hot").forEach(function (n) { n.classList.remove("edge-hot", "node-hot"); });
  }
  function renderLocalGraph(svg) {
    var st = wmState(svg), inc = st.hot ? incident(svg, st.hot) : null;
    wmLive(svg, st, inc);
    clearHot(svg);
    svg.querySelectorAll(".wm-sel").forEach(function (a) { a.classList.remove("wm-sel"); });
    svg.classList.toggle("wm-crowd", !!inc && inc.lines.length > wmCrowd);
    if (inc) {
      inc.lines.forEach(function (l) { l.classList.add("edge-hot"); });
      inc.nodes.forEach(function (p) { var a = st.nodes.get(p); if (a) a.classList.add("node-hot"); });
    }
    var match = st.matches[st.sel], selected = match && st.nodes.get(match.node);
    if (selected) selected.classList.add("wm-sel");
  }
  function setHot(svg, p) {
    var st = wmState(svg);
    if (st.hot === (p || "")) return;
    st.hot = p || "";
    wmFoot(svg);
    wmRender(svg);
  }
  // Leaving a node does not clear at once: the cursor crossing a gap between
  // nodes would strobe the highlight. Switching to another node also waits a
  // beat, since zoomed in the labels are wide hit areas and a straight cursor
  // path crosses several. Keyboard focus switches at once.
  var hotClear = null, hotSwitch = null;
  function hotRoot(target) { return target.closest && target.closest("svg.graph, svg.floor"); }
  function scheduleClear(svg) {
    clearTimeout(hotClear);
    hotClear = setTimeout(function () { hotClear = null; setHot(svg, null); }, wmHoverHold);
  }
  function hotFrom(e, immediate) {
    if (pan && pan.moved) return;
    var svg = hotRoot(e.target);
    if (!svg) return;
    var holder = e.target.closest("[data-node]");
    clearTimeout(hotClear); hotClear = null;
    clearTimeout(hotSwitch); hotSwitch = null;
    if (!holder) { scheduleClear(svg); return; }
    var p = holder.getAttribute("data-node");
    if (immediate || !wmState(svg).hot) { setHot(svg, p); return; }
    hotSwitch = setTimeout(function () { hotSwitch = null; setHot(svg, p); }, wmHoverSwitch);
  }
  document.addEventListener("mouseover", function (e) { hotFrom(e, false); });
  document.addEventListener("focusin", function (e) { hotFrom(e, true); });
  document.addEventListener("mouseout", function (e) {
    var svg = hotRoot(e.target);
    if (!svg || (e.relatedTarget && svg.contains(e.relatedTarget))) return;
    clearTimeout(hotSwitch); hotSwitch = null;
    scheduleClear(svg);
  });

  // --- overlay zoom, pan, filter (plan world-map-navigation) -----------
  // Presentational like the hover: the viewBox and a few classes change, the
  // URL and the trail do not. Nodes stay plain <a> links; a press that moves
  // past wmDragSlop pans and swallows the click that would follow. Only a
  // drawing in an overlay canvas is zoomable (world map, universe, graph); a
  // trail-pane map keeps normal scrolling.
  var zoomable = ".graph-canvas svg.floor:not(.wm-focus), .graph-canvas svg.graph, .graph-canvas svg.diagram";
  function mapSVG(target) { return target.closest && target.closest(zoomable); }
  function openOverlay() {
    return Array.prototype.find.call(document.querySelectorAll(".graph-backdrop"), shown) || null;
  }
  function mapFilter(el) {
    var panel = el.closest(".graph-panel");
    return panel && panel.querySelector(".map-filter");
  }
  function filterSVG(input) {
    var panel = input.closest(".graph-panel");
    return panel && panel.querySelector(zoomable);
  }
  function curBox(svg) { var st = wmState(svg); return st.box || st.base; }
  // viewBox writes coalesce to one per frame: a trackpad emits dozens of
  // events a second and every write repaints the whole SVG.
  function setBox(svg, box) {
    var st = wmState(svg);
    st.box = box;
    if (st.pending) return;
    st.pending = requestAnimationFrame(function () {
      st.pending = null;
      if (!svg.isConnected) return;
      paintBox(svg, st);
    });
  }
  function paintBox(svg, st) {
    var vb = st.box.join(" ");
    svg.setAttribute("viewBox", vb);
    if (st.focus) st.focus.setAttribute("viewBox", vb);
    // Hysteresis: labels appear past 1.8x and stay until below 1.5x, so a
    // gesture hovering around one level does not flip them in and out.
    var scale = st.base[2] / st.box[2];
    if (scale >= wmLabelZoomOn) svg.classList.add("zoomed");
    else if (scale < wmLabelZoomOff) svg.classList.remove("zoomed");
    wmSyncView(svg);
  }
  function resetBox(svg) { glideBox(svg, wmState(svg).base.slice()); }
  // Labels hold their screen size; the fit control doubles as a zoom readout.
  function wmSyncView(svg) {
    var canvas = svg.closest(".graph-canvas"), st = wmState(svg);
    if (!canvas) return;
    var w = wmView(svg);
    if (!w.k) return; // hidden: measured once shown
    var panel = canvas.closest(".graph-panel"), fit = panel && panel.querySelector(".graph-fit");
    if (fit) {
      var percent = Math.round(st.base[2] / w.box[2] * 100) + "%";
      if (fit.textContent !== percent) fit.textContent = percent;
      fit.setAttribute("aria-label", percent + " zoom, fit graph");
    }
    wmHoldK(svg, w.k);
  }
  // Map labels divide by --wm-k (library.css) to hold their screen size at
  // scale k; the cull waits for k to settle, so a gesture or a resize drag
  // writes the variable each frame but measures labels once.
  function wmHoldK(svg, k) {
    var st = wmState(svg);
    if (st.k === k) return;
    st.k = k;
    svg.style.setProperty("--wm-k", k.toFixed(4));
    if (st.focus) st.focus.style.setProperty("--wm-k", k.toFixed(4));
    clearTimeout(st.cullTimer);
    st.cullTimer = setTimeout(function () { wmCull(svg); }, wmCullSettle);
  }
  // Once a zoom settles, labels that would overlap an earlier one hide:
  // rest-state labels (landmarks, top ranks) claim space first. All rects
  // are read before any class is written, so this is one layout, not n.
  var wmCullSettle = 140; // ms after the last zoom step
  function wmCull(svg) {
    if (!svg.isConnected || !svg.classList.contains("world-map")) return;
    var labels = Array.prototype.slice.call(svg.querySelectorAll("text.floor-doc-label"));
    labels.sort(function (a, b) { return a.classList.contains("label-lod") - b.classList.contains("label-lod"); });
    labels.forEach(function (t) { t.classList.remove("wm-cull"); });
    var rects = labels.map(function (t) { return t.getBoundingClientRect(); });
    var placed = [], cull = [];
    rects.forEach(function (r, i) {
      if (!r.width) return; // not shown at this zoom (label-lod)
      var hit = placed.some(function (p) {
        return r.left < p.right && r.right > p.left && r.top < p.bottom && r.bottom > p.top;
      });
      if (hit) cull.push(labels[i]); else placed.push(r);
    });
    cull.forEach(function (t) { t.classList.add("wm-cull"); });
  }
  // Keyed zoom and reset glide instead of jumping; the pan coasts after a
  // flick. One motion at a time, and any new gesture stops it.
  var motionRaf = 0, wheelGoal = null;
  function stopMotion() { cancelAnimationFrame(motionRaf); motionRaf = 0; wheelGoal = null; }
  function glideBox(svg, to) {
    stopMotion();
    if (calm.matches) { setBox(svg, to); return; }
    var from = curBox(svg).slice(), start = performance.now(), dur = 260;
    (function step(now) {
      if (!svg.isConnected) { stopMotion(); return; }
      var t = Math.min(1, (now - start) / dur), ease = 1 - Math.pow(1 - t, 3);
      setBox(svg, from.map(function (v, i) { return v + (to[i] - v) * ease; }));
      motionRaf = t < 1 ? requestAnimationFrame(step) : 0;
    })(start);
  }
  function coast(svg, vx, vy, k) {
    stopMotion();
    if (calm.matches || Math.hypot(vx, vy) < 0.25) return;
    var last = performance.now();
    (function step(now) {
      if (!svg.isConnected) { stopMotion(); return; }
      var dt = Math.min(48, now - last), b = curBox(svg), decay = Math.pow(0.93, dt / 16);
      last = now;
      setBox(svg, [b[0] - vx * dt / k, b[1] - vy * dt / k, b[2], b[3]]);
      vx *= decay; vy *= decay;
      motionRaf = Math.hypot(vx, vy) > 0.02 ? requestAnimationFrame(step) : 0;
    })(last);
  }
  // Screen-to-SVG mapping without a layout flush per event: the element box
  // is measured once (re-measured on resize) and preserveAspectRatio's
  // letterbox is applied by hand.
  function wmView(svg, box) {
    var st = wmState(svg), v = box || curBox(svg);
    var r = st.rect && st.rect.width ? st.rect : (st.rect = svg.getBoundingClientRect());
    var k = Math.min(r.width / v[2], r.height / v[3]);
    return { box: v, k: k, left: r.left + (r.width - v[2] * k) / 2, top: r.top + (r.height - v[3] * k) / 2 };
  }
  function svgPoint(svg, cx, cy, box) {
    var w = wmView(svg, box);
    return { x: w.box[0] + (cx - w.left) / w.k, y: w.box[1] + (cy - w.top) / w.k };
  }
  // The cached rect is viewport-relative: drop it whenever anything scrolls
  // or the window resizes, and it is re-measured on the next gesture.
  function wmDropRects() {
    document.querySelectorAll(".graph-canvas svg").forEach(function (svg) {
      var st = wmStates.get(svg);
      if (st) st.rect = null;
    });
  }
  window.addEventListener("resize", function () {
    fitRoom();
    wmDropRects();
    var overlay = openOverlay(), svg = overlay && overlay.querySelector(zoomable);
    if (svg) wmSyncView(svg);
  });
  window.addEventListener("scroll", wmDropRects, { passive: true, capture: true });
  // The box after zooming by factor k about an SVG-space point (the centre
  // when null), clamped to [wmZoomMin, wmZoomMax] of the base box.
  function zoomTarget(svg, k, p, box) {
    var v = box || curBox(svg), b = wmState(svg).base;
    var scale = b[2] / (v[2] * k);
    if (scale < wmZoomMin) k = b[2] / (v[2] * wmZoomMin);
    if (scale > wmZoomMax) k = b[2] / (v[2] * wmZoomMax);
    if (!p) p = { x: v[0] + v[2] / 2, y: v[1] + v[3] / 2 };
    return [p.x - (p.x - v[0]) * k, p.y - (p.y - v[1]) * k, v[2] * k, v[3] * k];
  }
  // The factor follows the delta, so a trackpad's stream of small deltas
  // zooms smoothly and a mouse wheel's ±100 notch still steps about 18%.
  // Pinch arrives as a ctrl-wheel with small deltas and gets a steeper curve.
  // Listens on the map itself (hydrateMaps), never on the document: a
  // non-passive document wheel listener disables threaded scrolling app-wide.
  function onWheel(e) {
    var svg = e.currentTarget;
    e.preventDefault();
    if (pan) return;
    var d = e.deltaY * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? svg.clientHeight : 1);
    var rate = e.ctrlKey ? wmPinchRate : wmWheelRate;
    var k = Math.exp(Math.max(-wmWheelClamp, Math.min(wmWheelClamp, d)) * rate);
    var box = wheelGoal && wheelGoal.svg === svg ? wheelGoal.box : curBox(svg);
    var to = zoomTarget(svg, k, svgPoint(svg, e.clientX, e.clientY, box), box);
    if (calm.matches) { stopMotion(); setBox(svg, to); return; }
    if (wheelGoal && wheelGoal.svg === svg) { wheelGoal.box = to; return; }
    stopMotion();
    wheelGoal = { svg: svg, box: to };
    var last = performance.now();
    motionRaf = requestAnimationFrame(function step(now) {
      if (!svg.isConnected) { stopMotion(); return; }
      var goal = wheelGoal.box, current = curBox(svg);
      var ease = 1 - Math.exp(-(now - last) / 45);
      last = now;
      var next = current.map(function (v, i) { return v + (goal[i] - v) * ease; });
      var settled = next.every(function (v, i) { return Math.abs(v - goal[i]) < goal[2] * 0.00005; });
      setBox(svg, settled ? goal : next);
      if (settled) { motionRaf = 0; wheelGoal = null; }
      else motionRaf = requestAnimationFrame(step);
    });
  }
  // pan: {svg, x, y, box, k, moved, t, vx, vy}; v is the release velocity in px/ms.
  var pan = null, swallowClick = false;
  document.addEventListener("pointerdown", function (e) {
    swallowClick = false;
    var svg = mapSVG(e.target);
    if (!svg || e.button !== 0 || pan) return;
    stopMotion();
    var w = wmView(svg);
    pan = { svg: svg, pointer: e.pointerId, x: e.clientX, y: e.clientY, box: w.box, k: w.k, moved: false,
      t: performance.now(), px: e.clientX, py: e.clientY, vx: 0, vy: 0 };
  });
  document.addEventListener("pointermove", function (e) {
    if (!pan || pan.pointer !== e.pointerId) return;
    if (e.buttons === 0) { endPan(false); return; }
    var dx = e.clientX - pan.x, dy = e.clientY - pan.y;
    if (!pan.moved && Math.hypot(dx, dy) < wmDragSlop) return;
    if (!pan.moved) {
      pan.svg.setPointerCapture(e.pointerId);
      clearTimeout(hotClear); clearTimeout(hotSwitch);
      setHot(pan.svg, null);
    }
    pan.moved = true;
    pan.svg.classList.add("panning");
    var b = pan.box, now = performance.now(), dt = Math.max(1, now - pan.t);
    // Smoothed so the last jittery sample does not decide the coast.
    pan.vx = 0.7 * (e.clientX - pan.px) / dt + 0.3 * pan.vx;
    pan.vy = 0.7 * (e.clientY - pan.py) / dt + 0.3 * pan.vy;
    pan.t = now; pan.px = e.clientX; pan.py = e.clientY;
    setBox(pan.svg, [b[0] - dx / pan.k, b[1] - dy / pan.k, b[2], b[3]]);
  });
  function endPan(inertia) {
    if (!pan) return;
    pan.svg.classList.remove("panning");
    if (pan.svg.hasPointerCapture(pan.pointer)) pan.svg.releasePointerCapture(pan.pointer);
    swallowClick = pan.moved;
    // A release after a pause is a placement, not a flick.
    if (inertia && pan.moved && performance.now() - pan.t < 60) coast(pan.svg, pan.vx, pan.vy, pan.k);
    pan = null;
  }
  document.addEventListener("pointerup", function (e) { if (pan && pan.pointer === e.pointerId) endPan(true); });
  document.addEventListener("pointercancel", function (e) { if (pan && pan.pointer === e.pointerId) endPan(false); });
  window.addEventListener("blur", function () { endPan(false); stopMotion(); });
  document.addEventListener("dragstart", function (e) { if (mapSVG(e.target)) e.preventDefault(); });
  document.addEventListener("click", function (e) {
    if (!swallowClick) return;
    swallowClick = false;
    if (!mapSVG(e.target)) return;
    e.preventDefault();
    e.stopPropagation();
  }, true);
  document.addEventListener("dblclick", function (e) {
    var svg = mapSVG(e.target);
    if (svg && !e.target.closest("[data-node]")) resetBox(svg);
  });
  // Filter: lift nodes whose title or path contains the query; the scrim
  // recedes the rest. A hot node takes precedence and the filter view returns
  // when the hover clears (wmRender).
  function applyFilter(input) {
    var svg = filterSVG(input);
    if (!svg) return;
    var st = wmState(svg), q = input.value.trim().toLowerCase();
    st.hot = "";
    st.query = q;
    st.matches = q ? st.search.filter(function (n) { return n.text.indexOf(q) !== -1; }) : [];
    st.matchNodes = st.matches.map(function (m) { return m.node; });
    st.sel = 0;
    wmRender(svg);
    wmFoot(svg);
  }
  // Arrow keys walk the matches with a solid ring, bringing an off-screen
  // one into view; Enter opens a drawn match as a click would, and unfolds a
  // folded one onto the map first (the server redraws with it shown).
  function pickMatch(svg, i) {
    var st = wmState(svg);
    st.sel = i;
    wmRender(svg);
    wmFoot(svg);
    wmReveal(svg, st.matches[i].node);
  }
  function moveMatch(svg, delta) {
    var st = wmState(svg), n = st.matches.length;
    if (n) pickMatch(svg, (st.sel + delta + n) % n);
  }
  var pendingReveal = ""; // a folded match to select once its map arrives
  function wmReveal(svg, path) {
    // The soma's box, not a circle's centre: a universe world is a lobe path.
    var a = wmState(svg).nodes.get(path), c = a && a.querySelector(".soma");
    if (!c) return;
    var bb = c.getBBox(), x = bb.x + bb.width / 2, y = bb.y + bb.height / 2, b = curBox(svg);
    var mx = b[2] * 0.15, my = b[3] * 0.15;
    if (x > b[0] + mx && x < b[0] + b[2] - mx && y > b[1] + my && y < b[1] + b[3] - my) return;
    glideBox(svg, [x - b[2] / 2, y - b[3] / 2, b[2], b[3]]);
  }
  function openMatch(svg) {
    var st = wmState(svg), m = st.matches[st.sel];
    if (!m) return;
    if (m.node !== m.path) {
      var url = svg.getAttribute("data-reveal-url");
      if (!url || !window.htmx) return;
      pendingReveal = m.path;
      loadFragment(url + encodeURIComponent(m.path), svg.closest(".graph-canvas"));
      return;
    }
    var a = st.nodes.get(m.node);
    if (a) a.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, view: window }));
  }

  // Capture phase, so Esc with text clears the filter before the overlay's
  // own Esc handler would close the map.
  document.addEventListener("keydown", function (e) {
    var input = e.target;
    if (!input.classList || !input.classList.contains("map-filter")) return;
    if (e.key === "Escape" && input.value) {
      e.preventDefault(); e.stopPropagation();
      input.value = "";
      applyFilter(input);
      return;
    }
    var svg = filterSVG(input);
    if (!svg) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); moveMatch(svg, e.key === "ArrowDown" ? 1 : -1); }
    else if (e.key === "Enter") { e.preventDefault(); openMatch(svg); }
  }, true);
  document.addEventListener("input", function (e) {
    if (e.target.classList && e.target.classList.contains("map-filter")) applyFilter(e.target);
  });
  // Hydrate (from scan): a freshly swapped-in overlay map gets its wheel
  // listener, its filter input revealed (server-rendered hidden, since it is
  // inert without JS) and a pending filter re-applied. Hover timers and a pan
  // from the previous map are dropped so they cannot pin it in memory.
  function hydrateMaps(root) {
    if (!root.querySelectorAll) return;
    root.querySelectorAll(zoomable).forEach(function (svg) {
      if (wmStates.has(svg)) return;
      clearTimeout(hotClear); hotClear = null;
      clearTimeout(hotSwitch); hotSwitch = null;
      endPan(false);
      stopMotion();
      wmState(svg);
      wmSyncView(svg);
      svg.addEventListener("wheel", onWheel, { passive: false });
      var f = mapFilter(svg);
      if (f) { f.hidden = false; if (f.value) applyFilter(f); }
      if (svg.classList.contains("graph") && root !== document.body) graphArrived(svg);
      if (pendingReveal) {
        var st = wmState(svg), i = st.matches.findIndex(function (m) { return m.node === pendingReveal; });
        pendingReveal = "";
        if (i >= 0) pickMatch(svg, i);
      }
    });
  }

  // A map in a pane has no camera, but its labels still hold their screen
  // size at the fit scale, re-held whenever a pane opens beside it or the
  // window resizes.
  var paneMapSizes = new ResizeObserver(function (entries) {
    entries.forEach(function (e) {
      var svg = e.target;
      if (!svg.isConnected) { paneMapSizes.unobserve(svg); return; }
      wmState(svg).rect = null;
      var k = wmView(svg).k;
      if (k) wmHoldK(svg, k);
    });
  });
  function holdPaneMaps(root) {
    if (!root.querySelectorAll) return;
    root.querySelectorAll("svg.floor").forEach(function (svg) {
      if (!svg.closest(".graph-canvas")) paneMapSizes.observe(svg);
    });
  }

  // The inverse, for an SVG that leaves its canvas (the diagram popout):
  // camera state, timers and the wheel listener go, the base view returns,
  // and the next hydrateMaps starts it fresh.
  function dehydrate(svg) {
    var st = wmStates.get(svg);
    if (!st) return;
    cancelAnimationFrame(st.pending);
    clearTimeout(st.cullTimer);
    wmStates.delete(svg);
    svg.removeEventListener("wheel", onWheel);
    svg.classList.remove("zoomed", "panning");
    svg.style.removeProperty("--wm-k");
    svg.setAttribute("viewBox", st.base.join(" "));
  }

  function mountRoom() {
    mountNavigation();
    mountLibrarian();
    mountPaneChoices();
    restorePositions();
    showAllProgress();
    showSpineProgress();
    syncSchemeSwitch();
    syncReader();
  }
  document.addEventListener("DOMContentLoaded", function () {
    scan(document.body);
    // WebKit can fire DOMContentLoaded before the room stylesheet applies.
    // Wait for the columns to exist, without waiting for every image to load.
    stylesSettled().then(function () {
      mountRoom();
      showFocus();
    });
  });
  // The browser's own #fragment jump can land after our first pass.
  window.addEventListener("load", function () {
    if (!location.hash) return;
    restorePositions();
    showFocus();
  });
  function showFocus() {
    showFocusedPane();
    showSection(location.hash.slice(1));
  }
  // Rescan just the swapped subtree. after:settle fires for every swap (previews,
  // palette keystrokes), so re-center only when panes re-rendered: centering on
  // the rest yanked the viewport mid-read.
  document.addEventListener("htmx:after:settle", function (e) {
    var t = e.target;
    // The preview knows only a permalink. Follow the trail and Reader
    // state carried by the link that opened it.
    if (t.matches && t.matches('.preview-host > a[href^="/t/"] + .preview-card')) {
      var title = t.querySelector(".preview-title a");
      if (title) title.href = t.previousElementSibling.href;
      if (title && t.closest(".reader-table")) mountTablePreview(t);
    }
    if (t.matches && t.matches("#activity-people .presence")) {
      var count = t.closest("#activity-people").previousElementSibling.querySelector(".pulse-total");
      count.textContent = t.querySelector(".presence-list").dataset.count;
    }
    if (t === document.body) {
      adoptSavedScheme();
      mountRoom();
    }
    scan(t);
    // A history restore can carry a section in the URL without an
    // htmx request anchor. Apply it after restoring the reading layout.
    if (t === document.body) {
      showFocus();
    } else if ((t.matches && t.matches("main.canvas, .pane")) ||
               (t.querySelector && t.querySelector("main.canvas, .pane"))) {
      showFocusedPane();
    }
  });
})();

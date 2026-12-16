// The /big-screen Home Map: the house's floor plans drawn in ink on old
// parchment. Opening it (or "Draw it again") unfolds the sheet and inks
// the walls in from the middle of each floor outwards, writes the room
// names, and lights the candles. Everyone at the wall can light and snuff
// candles; only the signed-in admin can add, move or remove pins (Edit
// Pins). Pins are kept on the server (big_screen_map_pins) as percentages
// of each floor's drawing, never in the SVG. Untrusted text (floor names,
// pin labels) is always set with textContent.
(function () {
  "use strict";

  var $ = function (id) { return document.getElementById(id); };
  var root = $("bs-housemap");
  if (!root) return;
  var sheet = $("bs-hmap-sheet");
  var floorsEl = $("bs-hmap-floors");
  var statusEl = $("bs-hmap-status");
  var editBtn = $("bs-hmap-edit");
  var editor = $("bs-hmap-editor");
  var form = $("bs-hmap-form");
  var hint = $("bs-hmap-hint");
  var delBtn = $("bs-hmap-delete");
  var lightBox = $("bs-hmap-light");
  var lightSel = form.elements.light;
  var lightMsg = $("bs-hmap-light-msg");
  var lights = null; // Home Assistant's lights, loaded when editing starts
  var signin = $("bs-hmap-signin");
  var signinForm = $("bs-hmap-signin-form");
  var signinMsg = $("bs-hmap-signin-msg");
  var card = $("bs-map-card");
  var cardNote = $("bs-map-card-note");
  var cardThumb = $("bs-map-thumb");
  var SVGNS = "http://www.w3.org/2000/svg";
  var reduced = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : { matches: false };

  // The ink's timing, in seconds (the whole drawing settles by about 2.4 s).
  var INK = { wallsFrom: 0.55, wallsSpread: 1.35, perFloor: 0.18, names: 1.75, pins: 2.05, settle: 3.2, out: 0.5 };

  var data = { floors: [], pins: [], signed_in: false };
  var svgs = {}; // floor id + version -> parsed <svg> element (cleaned)
  var opener = null;
  var editing = false;
  var selected = null; // the pin being edited: a saved pin's copy, or a draft (id 0)
  var shown = 0; // which floor shows when there's only room for one
  var inkTimer = 0;

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    return n;
  }
  function svgEl(tag, attrs) {
    var n = document.createElementNS(SVGNS, tag);
    Object.keys(attrs || {}).forEach(function (k) { n.setAttribute(k, attrs[k]); });
    return n;
  }
  function say(msg, bad) {
    statusEl.textContent = msg || "";
    statusEl.classList.toggle("is-bad", !!bad);
  }
  function json(url, opts) {
    opts = opts || {};
    var headers = { Accept: "application/json" };
    if (opts.body !== undefined) headers["Content-Type"] = "application/json";
    return fetch(url, { method: opts.method || "GET", headers: headers, body: opts.body === undefined ? undefined : JSON.stringify(opts.body), credentials: "same-origin" })
      .then(function (r) {
        if (r.status === 204) return { r: r, d: {} };
        return r.json().catch(function () { return {}; }).then(function (d) { return { r: r, d: d }; });
      });
  }

  // ---- Glyphs: told by shape, not colour -----------------------------------------
  var PRINT = "M4.5 0.8c1.8 0 3 1.7 3 3.9 0 1.7-.9 2.8-1.6 3.4-.5.5-.9 1-.9 1.9h-1c0-.9-.4-1.4-.9-1.9C2.4 7.5 1.5 6.4 1.5 4.7c0-2.2 1.2-3.9 3-3.9zM3.4 11.2h2.2c.5 0 .9.4.9 1s-.6 2-2 2-2-1.4-2-2 .4-1 .9-1z";
  var PAW = "M12 13c3 0 5.5 2.6 5.5 5 0 1.7-1.3 2.5-2.8 2.5-1.2 0-1.8-.6-2.7-.6s-1.5.6-2.7.6c-1.5 0-2.8-.8-2.8-2.5 0-2.4 2.5-5 5.5-5z";
  function candleGlyph(lit) {
    var s = svgEl("svg", { viewBox: "-6 -24 58 82", "aria-hidden": "true", "class": "bs-glyph-candle" + (lit ? " is-lit" : "") });
    if (lit) {
      s.append(svgEl("circle", { "class": "halo", cx: "23", cy: "2", r: "24" }));
      s.append(svgEl("path", { "class": "line rays", d: "M23 -18v-5M8 -8l-5-4M38 -8l5-4" }));
    }
    s.append(svgEl("ellipse", { "class": "dish", cx: "23", cy: "50", rx: "19", ry: "5.5" }));
    s.append(svgEl("rect", { "class": "stick", x: "14", y: "16", width: "18", height: "34", rx: "2.5" }));
    s.append(svgEl("path", { "class": "line", d: "M23 16v-6" }));
    if (lit) s.append(svgEl("path", { "class": "flame", d: "M23 -13C27 -6 32 -1 32 5a9 9 0 0 1-18 0C14 -1 19 -6 23 -13z" }));
    else s.append(svgEl("path", { "class": "line", d: "M17 8l12 -6" }));
    return s;
  }
  function printsGlyph(paws) {
    var s = svgEl("svg", { viewBox: "0 0 40 40", "aria-hidden": "true", "class": "bs-glyph-prints" + (paws ? " is-paws" : "") });
    if (paws) {
      [[0, 0, -12], [16, 12, 10]].forEach(function (o) {
        var g = svgEl("g", { transform: "translate(" + o[0] + " " + o[1] + ") rotate(" + o[2] + " 12 16) scale(.9)" });
        g.append(svgEl("path", { d: PAW }));
        [[6.5, 9], [10, 6.5], [14, 6.5], [17.5, 9]].forEach(function (t) { g.append(svgEl("circle", { cx: String(t[0]), cy: String(t[1]), r: "1.9" })); });
        s.append(g);
      });
    } else {
      s.append(svgEl("path", { d: PRINT, transform: "translate(6 4) rotate(-10) scale(1.5)" }));
      s.append(svgEl("path", { d: PRINT, transform: "translate(21 16) rotate(10) scale(1.5)" }));
    }
    return s;
  }
  function mediaGlyph() {
    var s = svgEl("svg", { viewBox: "0 0 54 54", "aria-hidden": "true", "class": "bs-glyph-media" });
    s.append(svgEl("rect", { x: "8", y: "34", width: "26", height: "14", rx: "2" }));
    s.append(svgEl("circle", { cx: "15", cy: "41", r: "2" }));
    s.append(svgEl("path", { d: "M24 34V22q0-8 8-10" }));
    s.append(svgEl("path", { "class": "bell", d: "M30 12q10-12 20-6q4 10-8 16q-6 3-12-10z" }));
    return s;
  }
  var DOGGY = /\b(dog|dogs|pup|puppy|puppies|paw|paws|kennel)\b/i;
  function pinGlyph(p) {
    if (p.kind === "candle") return candleGlyph(p.lit);
    if (p.kind === "media") return mediaGlyph();
    return printsGlyph(DOGGY.test(p.label || ""));
  }
  root.querySelectorAll("[data-glyph]").forEach(function (g) {
    var k = g.dataset.glyph;
    g.append(k === "candle-on" ? candleGlyph(true) : k === "candle-off" ? candleGlyph(false) : k === "prints" ? printsGlyph(false) : k === "paws" ? printsGlyph(true) : mediaGlyph());
  });

  // ---- The ink: timings on the static parts ----------------------------------------
  function at(n, seconds) { n.style.setProperty("--d", seconds.toFixed(3) + "s"); }
  root.querySelectorAll("[data-d]").forEach(function (n) { at(n, parseFloat(n.dataset.d) || 0); });
  // Words written in a letter at a time.
  function writeInto(node, text, start, step) {
    node.textContent = "";
    var i = 0;
    text.split(" ").forEach(function (word, w) {
      if (w) { node.append(" "); i++; }
      var span = el("span", "bs-hmap-wd");
      Array.from(word).forEach(function (ch) {
        var c = el("span", "bs-hmap-ch", ch);
        at(c, start + (i++) * step);
        span.append(c);
      });
      node.append(span);
    });
  }
  root.querySelectorAll("[data-write]").forEach(function (n) {
    var text = n.textContent;
    n.setAttribute("aria-label", text);
    writeInto(n, text, parseFloat(n.dataset.write) || 0, parseFloat(n.dataset.step) || 0.02);
    Array.from(n.children).forEach(function (c) { c.setAttribute("aria-hidden", "true"); });
  });

  // ---- Floor drawings ----------------------------------------------------------------
  // The server already cleaned the SVG (internal/floorplan); this keeps to
  // the same short list again before anything reaches the page.
  var KEEP = { svg: 1, g: 1, path: 1, line: 1, polyline: 1, polygon: 1, rect: 1, circle: 1, ellipse: 1, text: 1, tspan: 1, title: 1, desc: 1 };
  var STROKES = "path,line,polyline,polygon,rect,circle,ellipse";
  function scrub(node) {
    Array.from(node.children).forEach(function (c) {
      if (c.namespaceURI !== SVGNS || !KEEP[c.localName]) { c.remove(); return; }
      Array.from(c.attributes).forEach(function (a) {
        var n = a.name.toLowerCase();
        if (n.indexOf("on") === 0 || n === "style" || n === "href" || n.indexOf(":") >= 0 || n === "id" || n === "class" || /url\s*\(/i.test(a.value)) c.removeAttribute(a.name);
      });
      scrub(c);
    });
  }
  function loadSVG(f) {
    var key = f.id + "@" + f.v;
    if (svgs[key]) return Promise.resolve(svgs[key]);
    return fetch("/api/big-screen/map/floors/" + encodeURIComponent(f.id) + "/svg?v=" + f.v, { credentials: "same-origin" })
      .then(function (r) { if (!r.ok) throw new Error(String(r.status)); return r.text(); })
      .then(function (text) {
        var doc = new DOMParser().parseFromString(text, "image/svg+xml");
        var svg = doc.documentElement;
        if (!svg || svg.namespaceURI !== SVGNS || svg.localName !== "svg") throw new Error("not svg");
        svg = document.importNode(svg, true);
        Array.from(svg.attributes).forEach(function (a) { if (a.name !== "viewBox" && a.name !== "preserveAspectRatio") svg.removeAttribute(a.name); });
        scrub(svg);
        svgs[key] = svg;
        return svg;
      });
  }

  // ---- Layout: how many floors side by side, and each plan's box -----------------
  function perPage() {
    return data.floors.length <= 2 && window.innerWidth >= 1000 ? data.floors.length : 1;
  }
  function fitPlans() {
    floorsEl.querySelectorAll(".bs-hmap-floor").forEach(function (fl) {
      var body = fl.querySelector(".bs-hmap-floor-body");
      var box = fl.querySelector(".bs-hmap-plan");
      if (!body || !box) return;
      var w = parseFloat(box.dataset.w), h = parseFloat(box.dataset.h);
      var bw = body.clientWidth, bh = body.clientHeight;
      if (!(bw > 0 && bh > 0 && w > 0 && h > 0)) return;
      var scale = Math.min(bw / w, bh / h);
      box.style.width = Math.floor(w * scale) + "px";
      box.style.height = Math.floor(h * scale) + "px";
    });
  }
  if (window.ResizeObserver) new ResizeObserver(fitPlans).observe(floorsEl);
  window.addEventListener("resize", function () {
    if (root.hidden) return;
    var page = perPage();
    if (floorsEl.dataset.page !== String(page)) build(false);
    else fitPlans();
  });

  // ---- Drawing the sheet ---------------------------------------------------------------
  // build lays the floors out; ink plays the drawing (false: just show it).
  function build(ink) {
    clearTimeout(inkTimer);
    var page = perPage();
    floorsEl.dataset.page = String(page);
    floorsEl.textContent = "";
    floorsEl.classList.toggle("is-single", page === 1);
    sheet.classList.toggle("is-one-floor", data.floors.length <= 1);
    if (!data.floors.length) {
      var empty = el("div", "bs-hmap-floor bs-hmap-empty");
      empty.append(el("p", "bs-hmap-empty-title", "No floors drawn yet"));
      empty.append(el("p", "", "Upload each floor’s plan as an SVG in the dashboard: Admin → Big Screen → Calendar · Immich · Map."));
      floorsEl.append(empty);
      sheet.dataset.ink = ink && !reduced.matches ? "in" : "rest";
      return Promise.resolve();
    }
    if (shown >= data.floors.length) shown = 0;
    var list = page === 1 ? [data.floors[shown]] : data.floors.slice();
    if (page === 1 && data.floors.length > 1) floorsEl.append(floorSwitch());
    var jobs = list.map(function (f, i) {
      var fl = el("section", "bs-hmap-floor bs-hmap-floor-" + (i + 1));
      if (i === list.length - 1 && list.length > 1) fl.classList.add("is-last");
      fl.setAttribute("aria-label", f.name);
      var head = el("h3", "bs-hmap-fhead");
      head.setAttribute("aria-label", f.name);
      writeInto(head, f.name.toUpperCase(), 1.2 + i * 0.2, 0.03);
      Array.from(head.children).forEach(function (c) { c.setAttribute("aria-hidden", "true"); });
      var body = el("div", "bs-hmap-floor-body");
      var box = el("div", "bs-hmap-plan");
      box.dataset.floor = f.id;
      box.dataset.w = f.width;
      box.dataset.h = f.height;
      body.append(box);
      fl.append(head, body);
      floorsEl.append(fl);
      return loadSVG(f).then(function (svg) {
        var art = svg.cloneNode(true);
        art.setAttribute("class", "bs-hmap-art");
        art.setAttribute("preserveAspectRatio", "none");
        art.setAttribute("aria-hidden", "true");
        art.setAttribute("focusable", "false");
        box.prepend(art);
        return { box: box, art: art, index: i };
      }).catch(function () {
        box.append(el("p", "bs-hmap-floor-missing", "This floor’s drawing couldn’t be loaded."));
        return { box: box, art: null, index: i };
      });
    });
    fitPlans();
    var animate = ink && !reduced.matches;
    sheet.dataset.ink = "";
    void sheet.offsetWidth; // restart every animation
    sheet.dataset.ink = animate ? "in" : "rest";
    return Promise.all(jobs).then(function (drawn) {
      fitPlans();
      drawn.forEach(function (d) {
        if (d.art && animate) inkFloor(d.art, d.index);
        renderPins(d.box, animate);
      });
      if (animate) {
        inkTimer = setTimeout(function () {
          sheet.dataset.ink = "rest";
          floorsEl.querySelectorAll(".bs-hmap-art").forEach(settle);
        }, INK.settle * 1000);
      }
    });
  }

  // inkFloor times each stroke by its distance from the floor's middle, so
  // the walls spread outwards; fills and room names follow.
  function inkFloor(art, index) {
    art.classList.add("is-inking");
    var shapes = Array.from(art.querySelectorAll(STROKES));
    var vb = art.viewBox && art.viewBox.baseVal;
    var cx = vb ? vb.x + vb.width / 2 : 0, cy = vb ? vb.y + vb.height / 2 : 0;
    var far = vb ? Math.hypot(vb.width / 2, vb.height / 2) : 1;
    var many = shapes.length > 1500;
    shapes.forEach(function (s, i) {
      var t;
      if (many) {
        t = i / shapes.length;
      } else {
        var b;
        try { b = s.getBBox(); } catch (e) { b = null; }
        t = b ? Math.min(1, Math.hypot(b.x + b.width / 2 - cx, b.y + b.height / 2 - cy) / far) : i / shapes.length;
      }
      s.setAttribute("pathLength", "1");
      s.classList.add("bs-ink");
      s.style.setProperty("--d", (INK.wallsFrom + index * INK.perFloor + t * INK.wallsSpread).toFixed(3) + "s");
    });
    Array.from(art.querySelectorAll("text")).forEach(function (n, i) {
      n.classList.add("bs-ink-word");
      n.style.setProperty("--d", (INK.names + index * INK.perFloor + i * 0.06).toFixed(3) + "s");
    });
  }
  // settle hands the drawing back its own dashes once the ink is dry.
  function settle(art) {
    art.classList.remove("is-inking");
    art.querySelectorAll(".bs-ink").forEach(function (s) { s.removeAttribute("pathLength"); s.classList.remove("bs-ink"); });
    art.querySelectorAll(".bs-ink-word").forEach(function (s) { s.classList.remove("bs-ink-word"); });
  }

  function floorSwitch() {
    var bar = el("div", "bs-hmap-switch");
    bar.setAttribute("role", "group");
    bar.setAttribute("aria-label", "Which floor the map shows");
    data.floors.forEach(function (f, i) {
      var b = el("button", "bs-hmap-switch-btn", f.name);
      b.type = "button";
      b.setAttribute("aria-pressed", String(i === shown));
      b.addEventListener("click", function () {
        if (i === shown) return;
        shown = i;
        build(false);
      });
      bar.append(b);
    });
    return bar;
  }

  // ---- Pins --------------------------------------------------------------------------
  function pinsOn(floorId) { return data.pins.filter(function (p) { return p.floor_id === floorId; }); }
  function describe(p) {
    var name = p.label || (p.kind === "candle" ? "A candle" : p.kind === "media" ? "Music" : "Someone");
    if (p.kind === "candle") return name + ": the candle " + (p.lit ? "burns" : "sleeps") + (p.linked ? " (it switches a light)" : "");
    if (p.kind === "media") return name + ": music plays here";
    return name + (DOGGY.test(p.label || "") ? ": the dogs" : ": someone is about");
  }
  function renderPins(box, pop) {
    box.querySelectorAll(".bs-pin").forEach(function (n) { n.remove(); });
    var list = pinsOn(box.dataset.floor);
    if (selected && !selected.id && selected.floor_id === box.dataset.floor) list = list.concat([selected]);
    list.forEach(function (p, i) {
      var interactive = editing || p.kind === "candle";
      var n = el(interactive ? "button" : "span", "bs-pin is-" + p.kind + (p.lit ? " is-lit" : "") + (pop ? " is-pop" : ""));
      if (interactive) n.type = "button";
      else n.setAttribute("role", "img");
      n.dataset.pin = String(p.id || 0);
      n.style.left = p.x_pct + "%";
      n.style.top = p.y_pct + "%";
      at(n, INK.pins + i * 0.05);
      if (selected && (selected.id ? selected.id === p.id : !p.id)) n.classList.add("is-selected");
      n.setAttribute("aria-label", editing ? describe(p) + ". Drag to move, or tap to change it." :
        p.kind === "candle" ? describe(p) + ". Tap to " + (p.lit ? "snuff it." : "light it.") : describe(p));
      n.append(pinGlyph(p));
      if (p.label) {
        var label = el("span", "bs-pin-label");
        label.setAttribute("aria-hidden", "true");
        if (pop) writeInto(label, p.label, INK.pins + 0.15 + i * 0.05, 0.02);
        else label.textContent = p.label;
        n.append(label);
      }
      if (interactive) wirePin(n, p, box);
      box.append(n);
    });
  }
  function renderAllPins() {
    floorsEl.querySelectorAll(".bs-hmap-plan").forEach(function (b) { renderPins(b, false); });
  }

  // A tap lights or snuffs the candle at once; a candle linked to a Home
  // Assistant light switches it too (if Home Assistant can't, the candle
  // still changes on the map and the status line says why).
  function lightCandle(p, btn) {
    var want = !p.lit;
    p.lit = want; // at once; put back if the server says no
    btn.classList.toggle("is-lit", want);
    renderAllPins();
    var name = p.label || "The light";
    if (p.linked) say(want ? "Turning " + name + " on…" : "Turning " + name + " off…");
    json("/api/big-screen/map/pins/" + p.id + "/toggle", { method: "POST", body: { lit: want } }).then(function (res) {
      if (res.r.ok) {
        if (res.d.pin) p.lit = !!res.d.pin.lit;
        renderAllPins();
        updateCard();
        var ha = res.d.ha;
        if (ha && !ha.ok) say(ha.error || "Home Assistant didn’t switch the light.", true);
        else say(ha ? name + (want ? " is on." : " is off.") : "");
        return;
      }
      p.lit = !want;
      renderAllPins();
      if (res.r.status !== 429) say(res.d.error || "The candle didn’t take.", true);
    }).catch(function () { p.lit = !want; renderAllPins(); say("Can’t reach the dashboard.", true); });
  }

  // ---- Home Assistant lights for the candle picker ------------------------------
  function lightLabel(l) {
    var state = l.state === "on" ? "on" : l.state === "off" ? "off" : l.state || "?";
    return (l.name ? l.name + " · " : "") + l.entity_id + " (" + state + ")";
  }
  function fillLights(chosen) {
    lightSel.textContent = "";
    var none = el("option", "", "Not linked");
    none.value = "";
    lightSel.append(none);
    var found = !chosen;
    (lights || []).forEach(function (l) {
      var o = el("option", "", lightLabel(l));
      o.value = l.entity_id;
      if (l.entity_id === chosen) found = true;
      lightSel.append(o);
    });
    if (!found) {
      var typed = el("option", "", chosen + " (typed)");
      typed.value = chosen;
      lightSel.append(typed);
    }
    lightSel.value = chosen || "";
  }
  function loadLights() {
    lightMsg.textContent = "Loading Home Assistant’s lights…";
    lightMsg.classList.remove("is-bad");
    return json("/api/big-screen/ha/lights?fresh=1").then(function (res) {
      if (res.r.status === 401) { needSignIn("Your sign-in ran out. Sign in again to keep editing."); return; }
      lights = res.d.lights || [];
      if (!res.r.ok) { lightMsg.textContent = res.d.error || "Couldn’t load Home Assistant’s lights."; lightMsg.classList.add("is-bad"); }
      else if (!res.d.configured) lightMsg.textContent = res.d.message || "Home Assistant isn’t set up.";
      else lightMsg.textContent = lights.length ? "" : "Home Assistant has no lights.";
      if (selected) fillLights(form.elements.entity_id.value.trim());
    }).catch(function () { lights = []; lightMsg.textContent = "Can’t reach the dashboard."; lightMsg.classList.add("is-bad"); });
  }
  lightSel.addEventListener("change", function () {
    form.elements.entity_id.value = lightSel.value;
  });
  form.elements.entity_id.addEventListener("input", function () {
    fillLights(form.elements.entity_id.value.trim().toLowerCase());
  });
  function syncLightBox(kind) {
    lightBox.hidden = kind !== "candle";
  }

  // ---- Edit Pins ---------------------------------------------------------------------
  function pctFrom(box, e) {
    var r = box.getBoundingClientRect();
    var clamp = function (v) { return Math.round(Math.min(100, Math.max(0, v)) * 100) / 100; };
    return { x: clamp((e.clientX - r.left) / r.width * 100), y: clamp((e.clientY - r.top) / r.height * 100) };
  }
  function wirePin(n, p, box) {
    var start = null, moved = false;
    n.addEventListener("pointerdown", function (e) {
      if (!editing) return;
      e.preventDefault();
      start = { x: e.clientX, y: e.clientY };
      moved = false;
      try { n.setPointerCapture(e.pointerId); } catch (err) { /* old browsers */ }
    });
    n.addEventListener("pointermove", function (e) {
      if (!editing || !start) return;
      if (!moved && Math.hypot(e.clientX - start.x, e.clientY - start.y) < 6) return;
      moved = true;
      n.classList.add("is-dragging");
      var at = pctFrom(box, e);
      n.style.left = at.x + "%";
      n.style.top = at.y + "%";
      n.dataset.x = at.x;
      n.dataset.y = at.y;
    });
    var end = function () {
      if (!start) return;
      start = null;
      n.classList.remove("is-dragging");
      if (moved) {
        var x = parseFloat(n.dataset.x), y = parseFloat(n.dataset.y);
        if (p.id) {
          var copy = Object.assign({}, p, { x_pct: x, y_pct: y });
          select(copy);
          savePin(copy, "Moved.");
        } else {
          selected.x_pct = x; selected.y_pct = y;
          renderAllPins();
        }
      }
    };
    n.addEventListener("pointerup", end);
    n.addEventListener("pointercancel", end);
    n.addEventListener("click", function (e) {
      e.stopPropagation();
      if (!editing) { if (p.kind === "candle") lightCandle(p, n); return; }
      if (moved) return;
      select(p.id ? Object.assign({}, p) : selected);
    });
    n.addEventListener("keydown", function (e) {
      if (!editing || !p.id) return;
      var step = e.shiftKey ? 2 : 0.5, dx = 0, dy = 0;
      if (e.key === "ArrowLeft") dx = -step; else if (e.key === "ArrowRight") dx = step;
      else if (e.key === "ArrowUp") dy = -step; else if (e.key === "ArrowDown") dy = step;
      else return;
      e.preventDefault();
      var copy = Object.assign({}, p, { x_pct: Math.min(100, Math.max(0, p.x_pct + dx)), y_pct: Math.min(100, Math.max(0, p.y_pct + dy)) });
      p.x_pct = copy.x_pct; p.y_pct = copy.y_pct;
      n.style.left = p.x_pct + "%"; n.style.top = p.y_pct + "%";
      select(copy, true);
      clearTimeout(n.saveTimer);
      n.saveTimer = setTimeout(function () { savePin(copy, "Moved."); }, 450);
    });
  }

  floorsEl.addEventListener("click", function (e) {
    if (!editing) return;
    var box = e.target.closest && e.target.closest(".bs-hmap-plan");
    if (!box || e.target.closest(".bs-pin")) return;
    var at = pctFrom(box, e);
    select({ id: 0, floor_id: box.dataset.floor, label: "", kind: "candle", entity_id: "", x_pct: at.x, y_pct: at.y, lit: false });
    form.elements.label.focus();
    say("New pin: give it a label and a type, then save it.");
  });

  function select(p, keepFocus) {
    selected = p;
    form.hidden = !p;
    hint.hidden = !!p;
    if (p) {
      form.elements.label.value = p.label || "";
      form.elements.entity_id.value = p.entity_id || "";
      Array.from(form.elements.kind).forEach(function (r) { r.checked = r.value === p.kind; });
      fillLights(p.entity_id || "");
      syncLightBox(p.kind);
      delBtn.textContent = p.id ? "Delete" : "Discard";
      delBtn.dataset.armed = "";
      $("bs-hmap-save").textContent = p.id ? "Save pin" : "Add pin";
    }
    renderAllPins();
    if (keepFocus && p && p.id) {
      var again = floorsEl.querySelector('.bs-pin[data-pin="' + p.id + '"]');
      if (again) again.focus();
    }
  }
  function formPin() {
    var kind = Array.from(form.elements.kind).filter(function (r) { return r.checked; })[0];
    return Object.assign({}, selected, {
      label: form.elements.label.value.trim(),
      kind: kind ? kind.value : "candle",
      entity_id: form.elements.entity_id.value.trim()
    });
  }
  function savePin(p, done) {
    var body = { label: p.label || "", kind: p.kind, entity_id: p.entity_id || "", x_pct: p.x_pct, y_pct: p.y_pct };
    var url = "/api/big-screen/map/pins", method = "POST";
    if (p.id) { url += "/" + p.id; method = "PUT"; } else body.floor_id = p.floor_id;
    say("Saving…");
    return json(url, { method: method, body: body }).then(function (res) {
      if (res.r.status === 401) { needSignIn("Your sign-in ran out. Sign in again to keep editing."); return; }
      if (!res.r.ok) { say(res.d.error || "Couldn’t save the pin.", true); return; }
      var saved = res.d.pin;
      var i = data.pins.findIndex(function (x) { return x.id === saved.id; });
      if (i >= 0) data.pins[i] = saved; else data.pins.push(saved);
      say(done || "Saved.");
      select(Object.assign({}, saved));
      updateCard();
    }).catch(function () { say("Can’t reach the dashboard.", true); });
  }
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    if (!selected) return;
    savePin(formPin(), selected.id ? "Saved." : "Pin added.");
  });
  // The type changes the pin straight away, so it can be seen before saving.
  form.addEventListener("change", function (e) {
    if (!selected || e.target === lightSel) return;
    var p = formPin();
    selected.kind = p.kind;
    selected.label = p.label;
    syncLightBox(p.kind);
    renderAllPins();
  });
  delBtn.addEventListener("click", function () {
    if (!selected) return;
    if (!selected.id) { select(null); say("Discarded."); return; }
    if (!delBtn.dataset.armed) {
      delBtn.dataset.armed = "1";
      delBtn.textContent = "Tap again to delete";
      setTimeout(function () { if (delBtn.dataset.armed) { delBtn.dataset.armed = ""; delBtn.textContent = "Delete"; } }, 3000);
      return;
    }
    var id = selected.id;
    json("/api/big-screen/map/pins/" + id, { method: "DELETE" }).then(function (res) {
      if (res.r.status === 401) { needSignIn("Your sign-in ran out. Sign in again to keep editing."); return; }
      if (!res.r.ok && res.r.status !== 404) { say(res.d.error || "Couldn’t delete the pin.", true); return; }
      data.pins = data.pins.filter(function (x) { return x.id !== id; });
      select(null);
      say("Pin deleted.");
      updateCard();
    }).catch(function () { say("Can’t reach the dashboard.", true); });
  });

  function setEditing(on) {
    editing = on;
    sheet.classList.toggle("is-editing", on);
    editBtn.textContent = on ? "Done Editing" : "Edit Pins";
    editBtn.setAttribute("aria-pressed", String(on));
    editor.hidden = !on;
    if (!on) { select(null); say(""); }
    else { hint.hidden = false; say(""); }
    renderAllPins();
  }
  editBtn.addEventListener("click", function () {
    if (editing) { setEditing(false); return; }
    editBtn.disabled = true;
    json("/api/auth/status").then(function (res) {
      if (res.d.signed_in) { startEditing(); return; }
      if (res.d.setup_required || res.d.configured === false) {
        say("Set an admin password on the dashboard first; then you can edit the pins here.", true);
        return;
      }
      needSignIn("");
    }).catch(function () { say("Can’t reach the dashboard.", true); })
      .finally(function () { editBtn.disabled = false; });
  });
  function startEditing() {
    // Reload as the admin, so each pin's entity id is there to edit.
    load().then(function () { setEditing(true); loadLights(); });
  }

  // ---- Signing in (the dashboard's own admin sign-in) -------------------------
  function needSignIn(msg) {
    if (editing) setEditing(false);
    signinMsg.textContent = msg || "";
    signin.hidden = false;
    signinForm.elements.password.value = "";
    signinForm.elements.password.focus();
  }
  function closeSignIn() {
    signin.hidden = true;
    signinMsg.textContent = "";
    editBtn.focus();
  }
  $("bs-hmap-signin-cancel").addEventListener("click", closeSignIn);
  signin.addEventListener("click", function (e) { if (e.target === signin) closeSignIn(); });
  signinForm.addEventListener("submit", function (e) {
    e.preventDefault();
    var pw = signinForm.elements.password.value;
    if (!pw) { signinMsg.textContent = "Type the admin password."; return; }
    signinMsg.textContent = "Signing in…";
    json("/api/auth/login", { method: "POST", body: { password: pw } }).then(function (res) {
      signinForm.elements.password.value = "";
      if (!res.r.ok) {
        signinMsg.textContent = res.r.status === 401 ? "That password isn’t right." : (res.d.error || "Couldn’t sign in.");
        signinForm.elements.password.focus();
        return;
      }
      signin.hidden = true;
      signinMsg.textContent = "";
      startEditing();
    }).catch(function () { signinMsg.textContent = "Can’t reach the dashboard."; });
  });

  // ---- Loading, opening and closing --------------------------------------------------
  function load() {
    return json("/api/big-screen/map").then(function (res) {
      if (!res.r.ok) throw new Error(res.d.error || "The map isn’t available.");
      data = { floors: res.d.floors || [], pins: res.d.pins || [], signed_in: !!res.d.signed_in };
      updateCard();
      return data;
    });
  }
  function sameFloors(a, b) {
    return a.length === b.length && a.every(function (f, i) { return f.id === b[i].id && f.v === b[i].v && f.name === b[i].name; });
  }

  function openMap(from) {
    opener = from || document.activeElement;
    root.hidden = false;
    document.body.classList.add("bs-hmap-open");
    say("");
    load().then(function () { return build(true); }).catch(function (err) {
      floorsEl.textContent = "";
      var p = el("div", "bs-hmap-floor bs-hmap-empty");
      p.append(el("p", "bs-hmap-empty-title", "The map can’t be shown"), el("p", "", err.message));
      floorsEl.append(p);
      sheet.dataset.ink = "rest";
    });
    $("bs-hmap-replay").focus({ preventScroll: true });
  }
  function closeMap(now) {
    if (root.hidden) return;
    if (editing) setEditing(false);
    signin.hidden = true;
    clearTimeout(inkTimer);
    var done = function () {
      root.hidden = true;
      document.body.classList.remove("bs-hmap-open");
      sheet.dataset.ink = "rest";
      floorsEl.textContent = "";
      if (opener && opener.focus && document.contains(opener)) opener.focus({ preventScroll: true });
    };
    if (now || reduced.matches) { done(); return; }
    sheet.dataset.ink = "out";
    inkTimer = setTimeout(done, INK.out * 1000);
  }
  $("bs-hmap-replay").addEventListener("click", function () {
    if (editing) setEditing(false);
    build(true);
  });
  $("bs-hmap-close").addEventListener("click", function () { closeMap(false); });
  var dockBtn = $("bs-map-open");
  if (dockBtn) dockBtn.addEventListener("click", function (e) { e.stopPropagation(); openMap(dockBtn); });
  if (card) card.addEventListener("click", function () { openMap(card); });

  document.addEventListener("keydown", function (e) {
    if (root.hidden || e.key !== "Escape") return;
    e.stopPropagation();
    if (!signin.hidden) closeSignIn();
    else if (editing && selected) select(null);
    else if (editing) setEditing(false);
    else closeMap(false);
  }, true);
  document.addEventListener("bs:idle", function () { closeMap(true); });
  // Someone changed the map (another display, or Admin): catch up without
  // drawing it all again.
  document.addEventListener("bs:map-refresh", function () {
    if (root.hidden) { loadCard(); return; }
    var before = data.floors;
    load().then(function () {
      if (!sameFloors(before, data.floors)) build(false);
      else renderAllPins();
    }).catch(function () { /* keep what's shown */ });
  });
  // Lights switched elsewhere (a wall switch, Home Assistant itself) show
  // up on the open map within a few seconds.
  setInterval(function () {
    if (root.hidden || editing || document.hidden || !data.pins.some(function (p) { return p.linked; })) return;
    var before = JSON.stringify(data.pins.map(function (p) { return [p.id, p.lit]; }));
    load().then(function () {
      if (JSON.stringify(data.pins.map(function (p) { return [p.id, p.lit]; })) !== before) renderAllPins();
    }).catch(function () { /* keep what's shown */ });
  }, 15000);
  document.addEventListener("visibilitychange", function () { if (!document.hidden && root.hidden) loadCard(); });

  // ---- The card on the wall ------------------------------------------------------------
  function updateCard() {
    if (!cardNote) return;
    var candles = data.pins.filter(function (p) { return p.kind === "candle"; });
    var lit = candles.filter(function (p) { return p.lit; }).length;
    if (!data.floors.length) cardNote.textContent = "No floor plans yet: add them in Admin → Big Screen.";
    else if (!candles.length) cardNote.textContent = data.floors.length + (data.floors.length === 1 ? " floor" : " floors") + ", drawn in ink";
    else cardNote.textContent = lit + " of " + candles.length + (candles.length === 1 ? " candle" : " candles") + " burning";
    var first = data.floors[0];
    if (cardThumb && first && cardThumb.dataset.v !== first.id + "@" + first.v) {
      cardThumb.dataset.v = first.id + "@" + first.v;
      cardThumb.textContent = "";
      var img = el("img");
      img.alt = "";
      img.src = "/api/big-screen/map/floors/" + encodeURIComponent(first.id) + "/svg?v=" + first.v;
      cardThumb.append(img);
      cardThumb.classList.add("has-plan");
    }
  }
  function loadCard() { load().catch(function (err) { if (cardNote) cardNote.textContent = err.message; }); }
  loadCard();
})();

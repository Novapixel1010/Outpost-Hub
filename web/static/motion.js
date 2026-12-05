// Rive animations: the header badge and per-card characters.
//
// The page includes this script only while Rive is enabled in the Admin
// panel (Theme tab) and something on the page is animated. Even then the
// Rive runtime (JS and WebAssembly) and the .riv files are downloaded only
// if this visitor hasn't turned animations off (the footer switch) and
// their device doesn't ask for reduced motion. Main themes are plain CSS
// and never wait for any of this.
//
// Instances:
//   - the header badge: #brand-mark[data-badge], state machine "status"
//     with bool inputs "hover" and "warning" (Caddy can't be reached);
//   - card characters: li.card[data-rive], state machine "card" with the
//     bool input "active", set while the card is hovered or focused (per
//     its data-rive-trigger: hover, focus or always).
// Files driven by data binding instead of state machine inputs (such as
// HyperNova's robot1) work too: each file's default view model instance is
// bound, and a value is set on the input of that name if there is one,
// else on the view model property of that name. On a card, "active" and
// "happy" follow the card and a "wave" trigger fires when it activates.
// Until an animation is drawing, and whenever it isn't, the page looks as
// it would without Rive.
//
// HOW TO SWAP A CARD ANIMATION: nothing to change here. In Edit mode click
// ✨ on a card and choose another .riv (or upload one; uploading a file with
// the same name replaces it everywhere). The page then gives the card a new
// data-rive URL (with a new ?v=), and this script loads that.
(function () {
  "use strict";
  var KEY = "outpost-motion"; // "off" when this visitor turned animations off
  var cfg = null; // runtime URLs, from <body data-rive-*>
  var toggle, control;
  var reduce = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;
  var runtime = null; // Promise of the Rive runtime, once requested
  var files = {}; // URL → Promise of a .riv file's bytes
  var instances = []; // every animation slot on the page
  var HIDE_PAUSE_MS = 700; // a card's "sink" transition, then it pauses

  function optedOut() {
    try { return localStorage.getItem(KEY) === "off"; } catch (e) { return false; }
  }
  function remember(off) {
    try {
      if (off) localStorage.setItem(KEY, "off");
      else localStorage.removeItem(KEY);
    } catch (e) {}
  }
  function reduced() { return !!(reduce && reduce.matches); }
  function allowed() { return !reduced() && !optedOut(); }

  function loadRuntime() {
    if (!runtime) {
      runtime = new Promise(function (resolve, reject) {
        if (window.rive && window.rive.Rive) { resolve(window.rive); return; }
        var s = document.createElement("script");
        s.src = cfg.runtime;
        s.async = true;
        s.onload = function () {
          if (window.rive && window.rive.Rive) resolve(window.rive);
          else reject(new Error("the Rive runtime didn't load"));
        };
        s.onerror = function () { reject(new Error("the Rive runtime didn't load")); };
        document.head.appendChild(s);
      }).then(function (rive) {
        rive.RuntimeLoader.setWasmUrl(cfg.wasm);
        // The default fallback is a CDN; use our copy.
        rive.RuntimeLoader.setWasmFallbackUrl(cfg.wasmFallback);
        // play() picks what to play once a file has loaded.
        rive.Rive.suppressDeprecationWarnings = ["default-state-machine", "state-machine-inputs"];
        return rive;
      });
      runtime.catch(function () { runtime = null; }); // allow a retry later
    }
    return runtime;
  }

  // loadFile fetches a .riv file once per URL and checks it's a Rive file
  // the runtime reads (format version 7) before the runtime itself is
  // downloaded, so a broken upload costs nothing.
  function loadFile(url) {
    if (!files[url]) {
      files[url] = fetch(url, { credentials: "same-origin" })
        .then(function (r) {
          if (!r.ok) throw new Error("no animation (" + r.status + ")");
          return r.arrayBuffer();
        })
        .then(function (buf) {
          var b = new Uint8Array(buf, 0, Math.min(buf.byteLength, 5));
          if (b.length < 5 || String.fromCharCode(b[0], b[1], b[2], b[3]) !== "RIVE" || b[4] !== 7) {
            throw new Error("not a Rive 7 file");
          }
          return buf;
        });
      files[url].catch(function () { delete files[url]; });
    }
    return files[url];
  }

  // ---- one animation slot ----

  function Instance(el, opts) {
    this.el = el;
    this.url = opts.url;
    this.machineName = opts.machine; // preferred state machine
    this.canvasClass = opts.canvasClass;
    this.liveEl = opts.liveEl || null; // gets .is-live while drawing
    this.trigger = opts.trigger || "always";
    this.inputs = {};
    this.vm = null; // the bound view model instance, if the file has one
    this.wanted = {}; // input values to apply once the state machine plays
    this.anim = null;
    this.canvas = null;
    this.machine = null;
    this.gen = 0; // bumped by stop(), so late callbacks of an old start do nothing
    this.pauseTimer = 0;
  }

  Instance.prototype.start = function () {
    if (this.anim || !allowed()) return;
    var self = this, my = ++this.gen, file;
    loadFile(this.url).then(function (buf) {
      if (my !== self.gen) throw new Error("stopped");
      file = buf;
      return loadRuntime();
    }).then(function (rive) {
      if (my !== self.gen || !allowed()) return;
      var canvas = self.canvas = document.createElement("canvas");
      canvas.className = self.canvasClass;
      canvas.setAttribute("aria-hidden", "true");
      self.el.appendChild(canvas);
      self.anim = new rive.Rive({
        buffer: file.slice(0), // the runtime may take ownership of it
        canvas: canvas,
        autoplay: false,
        layout: new rive.Layout({ fit: rive.Fit.Contain, alignment: rive.Alignment.Center }),
        onLoad: function () {
          if (my !== self.gen) return;
          try { self.play(); } catch (e) { self.stop(); return; }
          self.bindViewModel();
          // Show the canvas once it has drawn a frame.
          requestAnimationFrame(function () {
            requestAnimationFrame(function () { if (my === self.gen) self.drawn(); });
          });
        },
        // A state machine's inputs exist once it plays.
        onPlay: function () { if (my === self.gen) self.bindInputs(); },
        onLoadError: function () { if (my === self.gen) self.stop(); }
      });
    }).catch(function () { if (my === self.gen) self.stop(); });
  };

  // play starts the preferred state machine if the file has it, else its
  // first one, else its first animation.
  Instance.prototype.play = function () {
    var a = this.anim;
    a.resizeDrawingSurfaceToCanvas();
    var machines = a.stateMachineNames || [];
    this.machine = null;
    this.inputs = {};
    if (machines.length) {
      this.machine = machines.indexOf(this.machineName) !== -1 ? this.machineName : machines[0];
      a.play(this.machine);
    } else if (a.animationNames && a.animationNames.length) {
      a.play(a.animationNames[0]);
    }
  };

  Instance.prototype.bindInputs = function () {
    if (!this.machine) return;
    var self = this;
    this.inputs = {};
    (this.anim.stateMachineInputs(this.machine) || []).forEach(function (i) { self.inputs[i.name] = i; });
    Object.keys(this.wanted).forEach(function (k) { self.applyInput(k); });
  };

  Instance.prototype.bindViewModel = function () {
    var self = this;
    var a = this.anim;
    this.vm = null;
    // Only files with a view model: asking others logs a runtime warning.
    try {
      if (a.viewModelCount > 0) {
        var model = a.defaultViewModel();
        var inst = model && model.defaultInstance();
        if (inst) {
          a.bindViewModelInstance(inst);
          this.vm = inst;
        }
      }
    } catch (e) { this.vm = null; }
    if (this.vm) Object.keys(this.wanted).forEach(function (k) { self.applyInput(k); });
  };

  // vmProp returns the view model property name of the given kind
  // ("boolean" or "trigger"), or null.
  Instance.prototype.vmProp = function (kind, name) {
    if (!this.vm) return null;
    try { return this.vm[kind](name) || null; } catch (e) { return null; }
  };

  // has tells whether the file has a bool input or property called name.
  Instance.prototype.has = function (name) {
    return !!(this.inputs[name] || this.vmProp("boolean", name));
  };

  // fire fires a trigger input or view model trigger called name, if any.
  Instance.prototype.fire = function (name) {
    var input = this.inputs[name];
    try {
      if (input && input.fire) input.fire();
      else { var t = this.vmProp("trigger", name); if (t) t.trigger(); }
    } catch (e) {}
  };

  Instance.prototype.set = function (name, value) {
    this.wanted[name] = value;
    this.applyInput(name);
  };

  Instance.prototype.applyInput = function (name) {
    var input = this.inputs[name];
    try {
      if (input) input.value = this.wanted[name];
      else { var prop = this.vmProp("boolean", name); if (prop) prop.value = this.wanted[name]; }
    } catch (e) {}
  };

  Instance.prototype.drawn = function () {
    if (this.liveEl) this.liveEl.classList.add("is-live");
    else if (this.canvas) this.canvas.classList.add("is-live");
  };

  // stop frees the animation (its canvas and WebAssembly memory), leaving
  // the page as it is without Rive.
  Instance.prototype.stop = function () {
    this.gen++;
    clearTimeout(this.pauseTimer);
    if (this.liveEl) this.liveEl.classList.remove("is-live");
    if (this.anim) {
      try { this.anim.cleanup(); } catch (e) {}
      this.anim = null;
    }
    this.inputs = {};
    this.vm = null;
    this.machine = null;
    if (this.canvas) {
      this.canvas.remove();
      this.canvas = null;
    }
  };

  // ---- the header badge ----

  function setupBadge() {
    var slot = document.getElementById("brand-mark");
    if (!slot || !slot.dataset.badge) return;
    var inst = new Instance(slot, { url: slot.dataset.badge, machine: "status", canvasClass: "brand-canvas", liveEl: slot });
    inst.set("warning", slot.dataset.warning === "true");
    inst.set("hover", false);
    slot.addEventListener("pointerenter", function () { inst.set("hover", true); });
    slot.addEventListener("pointerleave", function () { inst.set("hover", false); });
    instances.push(inst);
  }

  // ---- card characters ----

  // RIVE CARD ANIMATION HOOK: Attach per-card .riv animation here (e.g., Movies/Jellyfin character pop-up)
  //
  // Every card the server marked with data-rive (a URL under /rive/cards/
  // or /rive/custom/, set per card in Edit mode) gets one instance. Its
  // canvas sits above the card's top edge (see .card-rive in style.css)
  // and ignores the pointer, so clicking the card opens the service as
  // usual. The "active" input is true while the card is hovered or
  // focused (data-rive-trigger "hover"), only focused ("focus"), or
  // always ("always"). A custom .riv without a "card" state machine or an
  // "active" input still works: its first animation shows while active.
  function setupCards() {
    var cards = document.querySelectorAll("li.card[data-rive]");
    Array.prototype.forEach.call(cards, function (card) {
      var inst = new Instance(card, {
        url: card.dataset.rive,
        machine: "card",
        canvasClass: "card-rive",
        trigger: card.dataset.riveTrigger || "hover"
      });
      inst.drawn = function () {
        // With an "active" input the hidden pose is blank, so the canvas
        // can stay visible; otherwise it shows only while active.
        if (this.canvas && (this.has("active") || this.wanted.active)) this.canvas.classList.add("is-live");
      };
      inst.activate = function (on) {
        if (!!this.wanted.active === on) return;
        this.set("active", on);
        this.set("happy", on);
        var self = this;
        clearTimeout(this.pauseTimer);
        if (!this.anim) return;
        if (on) {
          try { this.anim.play(this.machine || undefined); } catch (e) {}
          this.fire("wave");
          if (this.canvas) this.canvas.classList.add("is-live");
        } else {
          if (!this.has("active") && this.canvas) this.canvas.classList.remove("is-live");
          // Let it sink out of sight, then stop drawing frames.
          this.pauseTimer = setTimeout(function () {
            if (!self.wanted.active && self.anim) { try { self.anim.pause(); } catch (e) {} }
          }, HIDE_PAUSE_MS);
        }
      };
      var baseBind = inst.bindInputs;
      inst.bindInputs = function () {
        baseBind.call(this);
        if (!this.wanted.active) {
          var self = this;
          // Nothing to show yet: pause after the hidden pose has drawn.
          clearTimeout(this.pauseTimer);
          this.pauseTimer = setTimeout(function () {
            if (!self.wanted.active && self.anim) { try { self.anim.pause(); } catch (e) {} }
          }, 100);
        }
      };
      inst.wanted.active = inst.trigger === "always";
      bindTrigger(card, inst);
      instances.push(inst);
    });
  }

  function bindTrigger(card, inst) {
    if (inst.trigger === "always") return;
    var hovered = false, focused = false;
    function update() { inst.activate(focused || (inst.trigger === "hover" && hovered)); }
    if (inst.trigger === "hover") {
      card.addEventListener("pointerenter", function (e) { if (e.pointerType !== "touch") { hovered = true; update(); } });
      card.addEventListener("pointerleave", function () { hovered = false; update(); });
    }
    card.addEventListener("focusin", function (e) {
      var t = e.target;
      focused = !!(t && t.matches && (t.matches(":focus-visible") || inst.trigger === "hover"));
      update();
    });
    card.addEventListener("focusout", function () { focused = false; update(); });
  }

  // ---- all of them ----

  function startAll() { instances.forEach(function (i) { i.start(); }); }
  function stopAll() { instances.forEach(function (i) { i.stop(); }); }

  function update() {
    if (allowed()) startAll();
    else stopAll(); // opting out or reduced motion tears everything down
    label();
  }

  function label() {
    if (!toggle) return;
    var on = allowed();
    toggle.textContent = "Animations: " + (on ? "On" : "Off");
    toggle.disabled = reduced();
    toggle.title = reduced()
      ? "Off because this device is set to reduce motion"
      : on ? "Turn animations off on this device" : "Turn animations on on this device";
  }

  function onChange(mq, fn) {
    if (!mq) return;
    if (mq.addEventListener) mq.addEventListener("change", fn);
    else if (mq.addListener) mq.addListener(fn);
  }

  // Start once the page has loaded and the browser is idle, so animations
  // never hold up the dashboard.
  function whenIdle(fn) {
    var go = function () {
      if (window.requestIdleCallback) window.requestIdleCallback(fn, { timeout: 2000 });
      else setTimeout(fn, 200);
    };
    if (document.readyState === "complete") go();
    else window.addEventListener("load", go, { once: true });
  }

  document.addEventListener("DOMContentLoaded", function () {
    var d = document.body.dataset;
    if (!d.riveRuntime) return;
    cfg = { runtime: d.riveRuntime, wasm: d.riveWasm, wasmFallback: d.riveWasmFallback };
    toggle = document.getElementById("motion-toggle");
    control = document.getElementById("motion-control");
    setupBadge();
    setupCards();
    if (!instances.length) return;
    if (control) control.classList.add("ready");

    // The footer switch is shared with snow.js: whichever script binds it
    // flips the choice and fires "outpost-motion"; both listen for that.
    if (toggle && !toggle.dataset.bound) {
      toggle.dataset.bound = "rive";
      toggle.addEventListener("click", function () {
        remember(!optedOut()); // on → off, off → on
        document.dispatchEvent(new CustomEvent("outpost-motion"));
      });
    }
    document.addEventListener("outpost-motion", update);
    onChange(reduce, update);
    // Another tab turned animations on or off.
    window.addEventListener("storage", function (e) { if (e.key === KEY || e.key === null) update(); });
    // Free the animations when leaving; resume if the page comes back from
    // the back/forward cache.
    window.addEventListener("pagehide", stopAll);
    window.addEventListener("pageshow", function (e) { if (e.persisted) update(); });

    label(); // now; the animations themselves start when the browser is idle
    whenIdle(update);
  });
})();

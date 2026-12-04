// The animated header badge (Rive). The page includes this script only
// while animations are enabled in the Admin panel; even then the Rive
// runtime (JS and WebAssembly) and the .riv file are downloaded only if
// this visitor hasn't turned animations off and their device doesn't ask
// for reduced motion. Until the animation is drawing, and whenever it
// isn't, the static logo underneath shows, at the same size.
(function () {
  "use strict";
  var KEY = "outpost-motion"; // "off" when this visitor turned animations off
  var slot, toggle, control;
  var reduce = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;
  var runtime = null; // Promise of the Rive runtime, once requested
  var badge = null; // Promise of the .riv file's bytes, once requested
  var anim = null, canvas = null, machine = null, inputs = {};
  var gen = 0; // bumped by stop(), so late callbacks of an old start do nothing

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
        if (window.rive) { resolve(window.rive); return; }
        var s = document.createElement("script");
        s.src = slot.dataset.runtime;
        s.async = true;
        s.onload = function () {
          if (window.rive && window.rive.Rive) resolve(window.rive);
          else reject(new Error("the Rive runtime didn't load"));
        };
        s.onerror = function () { reject(new Error("the Rive runtime didn't load")); };
        document.head.appendChild(s);
      });
      runtime.catch(function () { runtime = null; }); // allow a retry later
    }
    return runtime;
  }

  // loadBadge fetches the .riv file and checks it's a Rive file the runtime
  // reads (format version 7) before the runtime itself is downloaded.
  function loadBadge() {
    if (!badge) {
      badge = fetch(slot.dataset.badge, { credentials: "same-origin" })
        .then(function (r) {
          if (!r.ok) throw new Error("no badge (" + r.status + ")");
          return r.arrayBuffer();
        })
        .then(function (buf) {
          var b = new Uint8Array(buf, 0, Math.min(buf.byteLength, 5));
          if (b.length < 5 || String.fromCharCode(b[0], b[1], b[2], b[3]) !== "RIVE" || b[4] !== 7) {
            throw new Error("not a Rive 7 file");
          }
          return buf;
        });
      badge.catch(function () { badge = null; });
    }
    return badge;
  }

  function setInput(name, value) {
    var input = inputs[name];
    if (input) {
      try { input.value = value; } catch (e) {}
    }
  }

  function start() {
    if (anim || !allowed()) return;
    var my = ++gen;
    var file;
    loadBadge().then(function (buf) {
      if (my !== gen) throw new Error("stopped");
      file = buf;
      return loadRuntime();
    }).then(function (rive) {
      if (my !== gen || !allowed()) return;
      rive.RuntimeLoader.setWasmUrl(slot.dataset.wasm);
      // The default fallback is a CDN; use our copy.
      rive.RuntimeLoader.setWasmFallbackUrl(slot.dataset.wasmFallback);
      // play() picks what to play once the file has loaded.
      if (rive.Rive) rive.Rive.suppressDeprecationWarnings = ["default-state-machine", "state-machine-inputs"];
      canvas = document.createElement("canvas");
      canvas.className = "brand-canvas";
      canvas.setAttribute("aria-hidden", "true");
      slot.appendChild(canvas);
      anim = new rive.Rive({
        buffer: file.slice(0), // the runtime may take ownership of it
        canvas: canvas,
        autoplay: false,
        layout: new rive.Layout({ fit: rive.Fit.Contain, alignment: rive.Alignment.Center }),
        onLoad: function () {
          if (my !== gen) return;
          try { play(); } catch (e) { stop(); return; }
          // Show the canvas once it has drawn a frame.
          requestAnimationFrame(function () {
            requestAnimationFrame(function () { if (my === gen) slot.classList.add("is-live"); });
          });
        },
        // A state machine's inputs exist once it plays.
        onPlay: function () { if (my === gen) bindInputs(); },
        onLoadError: function () { if (my === gen) stop(); }
      });
    }).catch(function () { if (my === gen) stop(); });
  }

  // play starts the badge's state machine: "status" if there is one (the
  // built-in badge), or a custom file's first one, or else its first
  // animation.
  function play() {
    anim.resizeDrawingSurfaceToCanvas();
    var machines = anim.stateMachineNames || [];
    machine = null;
    inputs = {};
    if (machines.length) {
      machine = machines.indexOf("status") !== -1 ? "status" : machines[0];
      anim.play(machine);
    } else if (anim.animationNames && anim.animationNames.length) {
      anim.play(anim.animationNames[0]);
    }
  }

  // bindInputs sets the state machine's inputs named warning (Caddy can't
  // be reached) and hover, if it has them.
  function bindInputs() {
    if (!machine) return;
    inputs = {};
    (anim.stateMachineInputs(machine) || []).forEach(function (i) { inputs[i.name] = i; });
    setInput("warning", slot.dataset.warning === "true");
    setInput("hover", slot.matches(":hover"));
  }

  // stop frees the animation (its canvas and WebAssembly memory) and shows
  // the static logo again.
  function stop() {
    gen++;
    slot.classList.remove("is-live");
    if (anim) {
      try { anim.cleanup(); } catch (e) {}
      anim = null;
    }
    inputs = {};
    machine = null;
    if (canvas) {
      canvas.remove();
      canvas = null;
    }
  }

  function update() {
    if (allowed()) start();
    else stop();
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

  // Start once the page has loaded and the browser is idle, so the
  // animation never holds up the dashboard.
  function whenIdle(fn) {
    var go = function () {
      if (window.requestIdleCallback) window.requestIdleCallback(fn, { timeout: 2000 });
      else setTimeout(fn, 200);
    };
    if (document.readyState === "complete") go();
    else window.addEventListener("load", go, { once: true });
  }

  document.addEventListener("DOMContentLoaded", function () {
    slot = document.getElementById("brand-mark");
    toggle = document.getElementById("motion-toggle");
    control = document.getElementById("motion-control");
    if (!slot) return;
    if (control) control.classList.add("ready");

    if (toggle) toggle.addEventListener("click", function () {
      remember(allowed()); // on → off, off → on
      update();
    });
    slot.addEventListener("pointerenter", function () { setInput("hover", true); });
    slot.addEventListener("pointerleave", function () { setInput("hover", false); });
    onChange(reduce, update);
    // Another tab turned animations on or off.
    window.addEventListener("storage", function (e) { if (e.key === KEY || e.key === null) update(); });
    // Free the animation when leaving; resume if the page comes back from
    // the back/forward cache.
    window.addEventListener("pagehide", stop);
    window.addEventListener("pageshow", function (e) { if (e.persisted) update(); });

    label(); // now; the animation itself starts when the browser is idle
    whenIdle(update);
  });
})();

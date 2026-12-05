// Outpost Hub: a light snowfall drawn on one <canvas> in #fx-layer.
//
// The page only loads this script when snow is on (Admin → Theme). It's
// decoration and nothing else:
//   - the layer never takes clicks or focus (pointer-events: none,
//     aria-hidden), so cards, search ("/") and Edit mode work as before;
//   - at most MAX_FLAKES flakes, drawn ~30 times a second, on a canvas
//     capped at 1.5× pixel density; nothing runs while the tab is hidden;
//   - nothing moves when the device asks for reduced motion, or when the
//     visitor turns animations off with the switch at the bottom of the
//     page (the same "outpost-motion" choice the Rive animations use).
//
// #fx-layer is a plain container: another effect (a custom canvas or a
// Rive animation) can draw into it instead. Set data-fx on the layer to
// anything other than "snow" before DOMContentLoaded and this script
// leaves it alone.
(function () {
  "use strict";

  var KEY = "outpost-motion";  // "off" when this visitor turned animations off
  var EVENT = "outpost-motion"; // fired on document when the switch flips
  var MAX_FLAKES = 80;
  var AREA_PER_FLAKE = 12000;  // px² of viewport per flake
  var FRAME_MS = 1000 / 30;
  var MAX_DPR = 1.5;

  var reduce = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;
  var layer, canvas, ctx, flakes = [], raf = 0, last = 0, colour = "", colourAge = 0;
  var w = 0, h = 0, dpr = 1;
  var toggle;

  function optedOut() {
    try { return window.localStorage.getItem(KEY) === "off"; } catch (e) { return false; }
  }
  function remember(off) {
    try {
      if (off) window.localStorage.setItem(KEY, "off");
      else window.localStorage.removeItem(KEY);
    } catch (e) { /* private mode: the choice lasts for this page only */ }
  }
  function reduced() { return !!(reduce && reduce.matches); }
  function allowed() { return !reduced() && !optedOut() && !document.hidden; }

  function readColour() {
    var c = getComputedStyle(document.documentElement).getPropertyValue("--snow").trim();
    colour = c || "rgb(255 255 255 / 85%)";
    colourAge = 0;
  }

  function flake(anywhere) {
    var r = 1 + Math.random() * 2.2;
    return {
      x: Math.random() * w,
      y: anywhere ? Math.random() * h : -r - Math.random() * 40,
      r: r,
      vy: 14 + r * 12 + Math.random() * 10,   // bigger flakes fall faster (px/s)
      sway: 6 + Math.random() * 18,           // side-to-side drift (px)
      phase: Math.random() * Math.PI * 2,
      freq: 0.4 + Math.random() * 0.8,        // drift speed (rad/s)
      a: 0.45 + Math.random() * 0.55
    };
  }

  function size() {
    dpr = Math.min(window.devicePixelRatio || 1, MAX_DPR);
    w = window.innerWidth;
    h = window.innerHeight;
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    var n = Math.min(MAX_FLAKES, Math.max(12, Math.round((w * h) / AREA_PER_FLAKE)));
    while (flakes.length < n) flakes.push(flake(true));
    flakes.length = n;
    readColour();
  }

  function frame(now) {
    raf = window.requestAnimationFrame(frame);
    var dt = now - last;
    if (dt < FRAME_MS) return;
    dt = Math.min(dt, 100) / 1000; // don't jump after a stall
    last = now;
    if (++colourAge > 60) readColour(); // follows theme and light/dark changes
    var t = now / 1000;
    ctx.clearRect(0, 0, w, h);
    ctx.fillStyle = colour;
    for (var i = 0; i < flakes.length; i++) {
      var f = flakes[i];
      f.y += f.vy * dt;
      if (f.y - f.r > h) { flakes[i] = f = flake(false); }
      var x = f.x + Math.sin(t * f.freq + f.phase) * f.sway;
      ctx.globalAlpha = f.a;
      ctx.beginPath();
      ctx.arc(x, f.y, f.r, 0, Math.PI * 2);
      ctx.fill();
    }
    ctx.globalAlpha = 1;
  }

  function start() {
    if (raf || !ctx) return;
    canvas.hidden = false;
    last = 0;
    raf = window.requestAnimationFrame(frame);
  }
  function stop() {
    if (raf) window.cancelAnimationFrame(raf);
    raf = 0;
    if (ctx) ctx.clearRect(0, 0, w, h);
    if (canvas) canvas.hidden = true; // nothing left on screen, nothing running
  }
  function update() {
    if (allowed()) start();
    else stop();
    label();
  }

  // The footer switch, when the Rive script isn't already handling it.
  function label() {
    if (!toggle) return;
    var on = !reduced() && !optedOut();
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

  document.addEventListener("DOMContentLoaded", function () {
    layer = document.getElementById("fx-layer");
    if (!layer || (layer.dataset.fx && layer.dataset.fx !== "snow")) return;
    layer.dataset.fx = "snow";

    toggle = document.getElementById("motion-toggle");
    var control = document.getElementById("motion-control");
    if (control) control.classList.add("ready");
    if (toggle && !toggle.dataset.bound) {
      // motion.js binds first when it has animations; otherwise snow does.
      toggle.dataset.bound = "snow";
      toggle.addEventListener("click", function () {
        remember(!optedOut()); // on → off, off → on
        document.dispatchEvent(new CustomEvent(EVENT));
      });
    }
    document.addEventListener(EVENT, update);

    canvas = document.createElement("canvas");
    canvas.className = "fx-snow";
    canvas.setAttribute("aria-hidden", "true");
    ctx = canvas.getContext("2d");
    if (!ctx) return;
    layer.appendChild(canvas);
    size();

    var resizeTimer = 0;
    window.addEventListener("resize", function () {
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(size, 150);
    });
    onChange(reduce, update);
    onChange(window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)"), readColour);
    document.addEventListener("visibilitychange", update);
    window.addEventListener("storage", function (e) { if (e.key === KEY || e.key === null) update(); });
    window.addEventListener("pagehide", stop);
    window.addEventListener("pageshow", function (e) { if (e.persisted) update(); });
    update();
  });
})();

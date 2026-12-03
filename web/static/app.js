// Progressive enhancements: the page works fully without this script.
(function () {
  "use strict";
  var root = document.documentElement;
  var KEY = "outpost-theme";

  function stored() {
    try { return localStorage.getItem(KEY); } catch (e) { return null; }
  }
  var saved = stored();
  if (saved === "light" || saved === "dark") root.dataset.theme = saved;

  document.addEventListener("DOMContentLoaded", function () {
    // Theme toggle.
    var btn = document.getElementById("theme");
    if (btn) btn.addEventListener("click", function () {
      var dark = root.dataset.theme
        ? root.dataset.theme === "dark"
        : window.matchMedia("(prefers-color-scheme: dark)").matches;
      root.dataset.theme = dark ? "light" : "dark";
      try { localStorage.setItem(KEY, root.dataset.theme); } catch (e) {}
    });

    // Replace icons that fail to load with the letter badge.
    document.querySelectorAll(".icon img").forEach(function (img) {
      function fail() { img.remove(); }
      if (img.complete && img.naturalWidth === 0) fail();
      else img.addEventListener("error", fail);
    });

    // Live search across cards.
    var input = document.getElementById("filter");
    var none = document.getElementById("no-match");
    if (!input) return;
    var cards = Array.prototype.slice.call(document.querySelectorAll(".card"));
    var groups = Array.prototype.slice.call(document.querySelectorAll(".group"));
    input.addEventListener("input", function () {
      var q = input.value.trim().toLowerCase();
      var shown = 0;
      cards.forEach(function (c) {
        var hit = !q || c.dataset.search.toLowerCase().indexOf(q) !== -1;
        c.hidden = !hit;
        if (hit) shown++;
      });
      groups.forEach(function (g) {
        g.hidden = !g.querySelector(".card:not([hidden])");
      });
      if (none) none.hidden = shown !== 0 || cards.length === 0;
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "/" && document.activeElement !== input) {
        e.preventDefault();
        input.focus();
      } else if (e.key === "Escape" && document.activeElement === input) {
        input.value = "";
        input.dispatchEvent(new Event("input"));
        input.blur();
      }
    });
  });
})();

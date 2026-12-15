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

  // Linkding search: while it's on, a search also asks /api/search (the
  // server asks Linkding; the token never reaches the page) and lists the
  // bookmarks above the cards. Cards are filtered at once as always;
  // bookmarks follow after a short pause, and a newer search cancels an
  // older one. Everything from Linkding is put in as text, never markup.
  function setupBookmarks(input) {
    if (input.dataset.bookmarks !== "on") return null;
    var box = document.getElementById("bookmark-results");
    if (!box) return null;
    var list = box.querySelector('[data-role="list"]');
    var note = box.querySelector('[data-role="note"]');
    var count = box.querySelector('[data-role="count"]');
    var name = input.dataset.bookmarksName || "Linkding";
    var timer = 0, ctrl = null, last = "";
    var DELAY = 275, MIN = 2;
    input.placeholder = "Search services and " + name + "…";

    function el(tag, cls, text) {
      var n = document.createElement(tag);
      if (cls) n.className = cls;
      if (text) n.textContent = text;
      return n;
    }
    function say(msg, bad) {
      note.textContent = msg || "";
      note.hidden = !msg;
      note.classList.toggle("is-bad", !!bad);
    }
    function clear() {
      clearTimeout(timer);
      if (ctrl) ctrl.abort();
      ctrl = null;
      last = "";
      list.textContent = "";
      count.textContent = "";
      say("");
      box.hidden = true;
      box.removeAttribute("aria-busy");
    }
    function host(u) {
      try { return new URL(u).host; } catch (e) { return ""; }
    }
    function render(d) {
      list.textContent = "";
      var items = d.results || [];
      count.textContent = items.length ? (d.count > items.length ? items.length + " of " + d.count : String(items.length)) : "";
      items.forEach(function (b) {
        var li = el("li", "bookmark");
        var a = el("a", "bookmark-link");
        a.href = b.url;
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        var top = el("span", "bookmark-top");
        top.appendChild(el("span", "bookmark-title", b.title || b.url));
        top.appendChild(el("span", "source-badge", d.source || name));
        a.appendChild(top);
        a.appendChild(el("span", "bookmark-host", host(b.url)));
        if (b.description) a.appendChild(el("span", "bookmark-desc", b.description));
        if (b.notes) a.appendChild(el("span", "bookmark-notes", b.notes));
        li.appendChild(a);
        if (b.tags && b.tags.length) {
          var tags = el("ul", "bookmark-tags");
          tags.setAttribute("aria-label", "Tags");
          b.tags.forEach(function (t) { tags.appendChild(el("li", "tag-pill", "#" + t)); });
          li.appendChild(tags);
        }
        list.appendChild(li);
      });
      if (d.status === "error") say(d.error || ("Couldn’t search " + name + " right now."), true);
      else if (!items.length) say("No bookmarks match.");
      else say("");
    }
    function run(q) {
      if (ctrl) ctrl.abort();
      ctrl = typeof AbortController === "function" ? new AbortController() : null;
      var mine = ctrl;
      box.setAttribute("aria-busy", "true");
      if (!list.firstChild) say("Searching " + name + "…");
      fetch("/api/search?q=" + encodeURIComponent(q), { headers: { Accept: "application/json" }, signal: mine ? mine.signal : undefined })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || (name + " search isn’t available (" + r.status + ")."));
            return d;
          });
        })
        .then(function (d) {
          if (q !== last) return; // a newer search is on its way
          render(d);
        }, function (err) {
          if (err && err.name === "AbortError") return;
          if (q !== last) return;
          list.textContent = "";
          count.textContent = "";
          say(err instanceof TypeError ? "Couldn’t reach the dashboard to search " + name + "." : err.message, true);
        })
        .then(function () { if (q === last) box.removeAttribute("aria-busy"); });
    }
    return {
      search: function (raw) {
        var q = raw.trim().replace(/\s+/g, " ");
        if (q.length < MIN) { clear(); return; }
        if (q === last) return;
        last = q;
        box.hidden = false;
        clearTimeout(timer);
        timer = setTimeout(function () { run(q); }, DELAY);
      }
    };
  }

  // Tabs add-on: the tab links work as plain links (?tab=); here they
  // switch panels in place. While searching, every tab's matches are
  // shown under the tab's name, and each tab shows how many it has.
  function setupTabs(onPick) {
    var bar = document.querySelector(".dash-tabs");
    if (!bar) return null;
    var tabs = Array.prototype.slice.call(bar.querySelectorAll("[data-tab]"));
    var panels = Array.prototype.slice.call(document.querySelectorAll("[data-tab-panel]"));
    var active = (tabs.filter(function (t) { return t.getAttribute("aria-selected") === "true"; })[0] || tabs[0]).dataset.tab;
    var searching = false;

    function panel(id) {
      for (var i = 0; i < panels.length; i++) if (panels[i].dataset.tabPanel === id) return panels[i];
      return null;
    }
    function show() {
      tabs.forEach(function (t) {
        var on = t.dataset.tab === active;
        t.classList.toggle("is-active", on);
        t.setAttribute("aria-selected", on ? "true" : "false");
        t.tabIndex = on ? 0 : -1;
      });
      if (!searching) panels.forEach(function (p) { p.hidden = p.dataset.tabPanel !== active; });
    }
    function pick(id, focus) {
      active = id;
      if (searching && onPick) onPick(); // leaving the search for one tab
      show();
      try { history.replaceState(null, "", "?tab=" + encodeURIComponent(id)); } catch (e) {}
      if (focus) {
        var t = tabs.filter(function (x) { return x.dataset.tab === id; })[0];
        if (t) t.focus();
      }
    }
    tabs.forEach(function (t, i) {
      t.addEventListener("click", function (e) {
        if (e.ctrlKey || e.metaKey || e.shiftKey || e.button > 0) return; // new tab/window
        e.preventDefault();
        pick(t.dataset.tab, false);
      });
      t.addEventListener("keydown", function (e) {
        var to = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1
          : e.key === "Home" ? 0 : e.key === "End" ? tabs.length - 1 : null;
        if (to === null) return;
        e.preventDefault();
        pick(tabs[(to + tabs.length) % tabs.length].dataset.tab, true);
      });
    });
    return {
      // filtered tells the tabs a search ran (q = "" when it was cleared).
      filtered: function (q) {
        searching = !!q;
        bar.classList.toggle("is-searching", searching);
        panels.forEach(function (p) {
          var hits = p.querySelectorAll(".card:not([hidden])").length;
          var t = tabs.filter(function (x) { return x.dataset.tab === p.dataset.tabPanel; })[0];
          var count = t && t.querySelector('[data-role="count"]');
          if (count) count.textContent = searching ? String(hits) : count.dataset.total;
          if (t) t.classList.toggle("has-none", searching && !hits);
          var title = p.querySelector('[data-role="panel-title"]');
          if (title) title.hidden = !searching;
          var empty = p.querySelector('[data-role="tab-empty"]');
          if (empty) empty.hidden = searching;
          p.hidden = searching ? !hits : p.dataset.tabPanel !== active;
        });
        if (!searching) show();
      }
    };
  }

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
    var tabs = setupTabs(function () {
      // Picking a tab while searching clears the search.
      if (!input || !input.value) return;
      input.value = "";
      input.dispatchEvent(new Event("input"));
    });
    if (!input) return;
    var cards = Array.prototype.slice.call(document.querySelectorAll(".card"));
    var groups = Array.prototype.slice.call(document.querySelectorAll(".group"));
    var bookmarks = setupBookmarks(input);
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
      if (none) none.hidden = shown !== 0 || cards.length === 0 || !q;
      if (tabs) tabs.filtered(q);
      if (bookmarks) bookmarks.search(input.value);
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

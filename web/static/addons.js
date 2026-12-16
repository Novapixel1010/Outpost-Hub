// Outpost Hub: header add-ons (Admin panel → Add-ons).
//
// Time & Date: shows the visitor's local time and date next to the title,
// formatted by the browser (Intl.DateTimeFormat) in the visitor's own time
// zone. It redraws once a minute, on the minute, with one timer; nothing
// is fetched from the server. The page only loads this script while the
// clock is on.
//
// Calendar sync: when it's on, the pill is a button that opens a month
// calendar (#addon-calendar). Events come from GET /api/addons/calendar,
// which asks BeaconCal on the server; the API key never reaches the page.
// Days with events get dots; clicking a day lists them. The calendar
// closes on Escape or a click outside it.
//
// Other add-ons (e.g. weather) get their own setup function below, each
// working on its own element in #header-addons.
(function () {
  "use strict";

  function setupClock() {
    var el = document.getElementById("addon-clock");
    if (!el) return;
    var timeEl = el.querySelector(".addon-clock-time");
    var dateEl = el.querySelector(".addon-clock-date");
    var timer = 0;

    var timeOpts = { hour: "numeric", minute: "2-digit" };
    var fmt = el.dataset.format;
    if (fmt === "12h") timeOpts.hour12 = true;
    else if (fmt === "24h") { timeOpts.hourCycle = "h23"; timeOpts.hour = "2-digit"; }
    var timeFmt, dateFmt, fullFmt;
    try {
      timeFmt = new Intl.DateTimeFormat(undefined, timeOpts);
      dateFmt = new Intl.DateTimeFormat(undefined, { weekday: "short", month: "short", day: "numeric" });
      fullFmt = new Intl.DateTimeFormat(undefined, { dateStyle: "full", timeStyle: "short", hour12: timeOpts.hour12, hourCycle: timeOpts.hourCycle });
    } catch (e) {
      return; // no Intl: leave the clock out
    }

    function pad(n) { return (n < 10 ? "0" : "") + n; }
    function draw() {
      var now = new Date();
      timeEl.textContent = timeFmt.format(now);
      dateEl.textContent = dateFmt.format(now);
      if (el.tagName === "TIME") el.setAttribute("datetime", now.getFullYear() + "-" + pad(now.getMonth() + 1) + "-" + pad(now.getDate()) +
        "T" + pad(now.getHours()) + ":" + pad(now.getMinutes()));
      el.title = fullFmt.format(now);
      el.classList.add("is-ready");
    }
    function stop() { clearTimeout(timer); timer = 0; }
    // Redraw now, then just after the next minute starts.
    function tick() {
      stop();
      if (!el.isConnected) return; // the element was replaced: stop for good
      draw();
      timer = setTimeout(tick, 60000 - (Date.now() % 60000) + 50);
    }

    // Background tabs delay timers: catch up as soon as the page shows.
    document.addEventListener("visibilitychange", function () { if (!document.hidden) tick(); });
    window.addEventListener("pageshow", function (e) { if (e.persisted) tick(); });
    window.addEventListener("pagehide", stop);
    tick();
    if (el.dataset.calendar === "on") setupCalendar(el, timeFmt);
  }

  // ---- calendar popover ----

  function setupCalendar(btn, timeFmt) {
    var pop = document.getElementById(btn.getAttribute("aria-controls"));
    if (!pop) return;
    var anchor = btn.parentNode;
    var monthFmt, dayFmt, weekdayFmt;
    try {
      monthFmt = new Intl.DateTimeFormat(undefined, { month: "long", year: "numeric" });
      dayFmt = new Intl.DateTimeFormat(undefined, { weekday: "long", month: "long", day: "numeric" });
      weekdayFmt = new Intl.DateTimeFormat(undefined, { weekday: "narrow" });
    } catch (e) { return; }
    var tz = "";
    try { tz = Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch (e) { /* offset only */ }
    // The week starts where the visitor's locale starts it (Sunday if unknown).
    var firstDay = 0;
    try {
      var info = new Intl.Locale(navigator.language || "en-US");
      var wi = info.getWeekInfo ? info.getWeekInfo() : info.weekInfo;
      if (wi && wi.firstDay) firstDay = wi.firstDay % 7;
    } catch (e) { /* Sunday */ }

    var view = null;      // { y, m } (m 0–11) of the month shown
    var selected = "";    // "YYYY-MM-DD" whose events are listed
    var data = {};        // "YYYY-MM" → { at, days, error }
    var loading = "";     // month being fetched
    var CACHE_MS = 60000;

    // Built once; filled in by draw().
    var head = mk("div", "cal-head");
    var prev = mk("button", "cal-nav", "‹");
    var next = mk("button", "cal-nav", "›");
    var title = mk("h2", "cal-title");
    title.id = pop.id + "-title";
    prev.type = next.type = "button";
    prev.setAttribute("aria-label", "Previous month");
    next.setAttribute("aria-label", "Next month");
    head.appendChild(prev); head.appendChild(title); head.appendChild(next);
    var grid = mk("div", "cal-grid");
    grid.setAttribute("role", "grid");
    grid.setAttribute("aria-labelledby", title.id);
    var note = mk("p", "cal-note");
    note.setAttribute("role", "status");
    var details = mk("div", "cal-details");
    details.setAttribute("aria-live", "polite");
    pop.appendChild(head); pop.appendChild(grid); pop.appendChild(note); pop.appendChild(details);
    pop.setAttribute("aria-labelledby", title.id);
    pop.removeAttribute("aria-label");

    function mk(tag, cls, text) {
      var n = document.createElement(tag);
      if (cls) n.className = cls;
      if (text) n.textContent = text;
      return n;
    }
    function pad(n) { return (n < 10 ? "0" : "") + n; }
    function key(y, m, d) { return y + "-" + pad(m + 1) + (d ? "-" + pad(d) : ""); }
    function todayKey() { var n = new Date(); return key(n.getFullYear(), n.getMonth(), n.getDate()); }

    function load(y, m) {
      var k = key(y, m);
      var have = data[k];
      if ((have && Date.now() - have.at < CACHE_MS) || loading === k) return;
      loading = k;
      var q = "month=" + k + "&offset=" + (-new Date(y, m, 15).getTimezoneOffset()) + (tz ? "&tz=" + encodeURIComponent(tz) : "");
      fetch("/api/addons/calendar?" + q, { headers: { Accept: "application/json" } })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "The calendar isn’t available (" + r.status + ").");
            return d;
          });
        })
        .then(function (d) {
          data[k] = { at: Date.now(), days: d.days || {}, error: d.status === "error" ? (d.error || "Couldn’t load events.") : "", truncated: !!d.truncated };
        }, function (err) {
          data[k] = { at: Date.now(), days: (have && have.days) || {}, error: err instanceof TypeError ? "Couldn’t reach the dashboard to load events." : err.message };
        })
        .then(function () {
          if (loading === k) loading = "";
          if (view && key(view.y, view.m) === k && !pop.hidden) draw(false);
        });
    }

    function draw(focusSelected) {
      var y = view.y, m = view.m, k = key(y, m);
      var month = data[k];
      title.textContent = monthFmt.format(new Date(y, m, 1));
      var keep = document.activeElement && grid.contains(document.activeElement) ? document.activeElement.dataset.date : "";
      grid.textContent = "";
      var row = mk("div", "cal-row cal-weekdays");
      row.setAttribute("role", "row");
      for (var i = 0; i < 7; i++) {
        // 2023-01-01 was a Sunday.
        var wd = new Date(2023, 0, 1 + (firstDay + i) % 7);
        var h = mk("span", "cal-wd", weekdayFmt.format(wd));
        h.setAttribute("role", "columnheader");
        h.setAttribute("aria-label", new Intl.DateTimeFormat(undefined, { weekday: "long" }).format(wd));
        row.appendChild(h);
      }
      grid.appendChild(row);
      var lead = (new Date(y, m, 1).getDay() - firstDay + 7) % 7;
      var count = new Date(y, m + 1, 0).getDate();
      var today = todayKey();
      var focusKey = keep || (selected && selected.indexOf(k) === 0 ? selected : (today.indexOf(k) === 0 ? today : key(y, m, 1)));
      var cells = Math.ceil((lead + count) / 7) * 7;
      for (var c = 0; c < cells; c++) {
        if (c % 7 === 0) { row = mk("div", "cal-row"); row.setAttribute("role", "row"); grid.appendChild(row); }
        var d = c - lead + 1;
        if (d < 1 || d > count) {
          var blank = mk("span", "cal-day is-outside");
          blank.setAttribute("role", "gridcell");
          blank.setAttribute("aria-hidden", "true");
          row.appendChild(blank);
          continue;
        }
        var dk = key(y, m, d);
        var evs = (month && month.days[dk]) || [];
        var cell = mk("span", "cal-cell");
        cell.setAttribute("role", "gridcell");
        var b = mk("button", "cal-day");
        b.type = "button";
        b.dataset.date = dk;
        b.tabIndex = dk === focusKey ? 0 : -1;
        b.appendChild(mk("span", "cal-num", String(d)));
        var label = dayFmt.format(new Date(y, m, d));
        if (evs.length) {
          var dots = mk("span", "cal-dots");
          dots.setAttribute("aria-hidden", "true");
          for (var j = 0; j < Math.min(evs.length, 3); j++) dots.appendChild(mk("span", "cal-dot"));
          b.appendChild(dots);
          b.classList.add("has-events");
          label += ", " + evs.length + (evs.length === 1 ? " event" : " events");
        }
        if (dk === today) { b.classList.add("is-today"); b.setAttribute("aria-current", "date"); }
        if (dk === selected) { b.classList.add("is-selected"); b.setAttribute("aria-pressed", "true"); }
        b.setAttribute("aria-label", label);
        cell.appendChild(b);
        row.appendChild(cell);
      }
      // A subtle note: loading, or why there are no dots.
      if (!month) { note.textContent = "Loading events…"; note.className = "cal-note"; }
      else if (month.error) { note.textContent = month.error; note.className = "cal-note is-bad"; }
      else if (month.truncated) { note.textContent = "Some events aren’t shown: this month has too many."; note.className = "cal-note"; }
      else { note.textContent = ""; note.className = "cal-note"; }
      note.hidden = !note.textContent;
      drawDetails();
      if (focusSelected) {
        var f = grid.querySelector('.cal-day[tabindex="0"]');
        if (f) f.focus();
      } else if (keep) {
        var again = grid.querySelector('.cal-day[data-date="' + keep + '"]');
        if (again) again.focus();
      }
    }

    function eventTime(e) {
      if (e.all_day || !e.start) return e.part === "last" && e.end ? "Until " + fmt(e.end) : "All day";
      switch (e.part) {
        case "first": return "From " + fmt(e.start);
        case "last": return "Until " + fmt(e.end);
        default: return e.end && e.end !== e.start ? fmt(e.start) + " – " + fmt(e.end) : fmt(e.start);
      }
    }
    function fmt(iso) {
      var t = new Date(iso);
      return isNaN(t) ? "" : timeFmt.format(t);
    }

    function drawDetails() {
      details.textContent = "";
      if (!selected || selected.indexOf(key(view.y, view.m)) !== 0) { details.hidden = true; return; }
      details.hidden = false;
      var parts = selected.split("-");
      details.appendChild(mk("h3", "cal-details-title", dayFmt.format(new Date(+parts[0], +parts[1] - 1, +parts[2]))));
      var month = data[key(view.y, view.m)];
      var evs = (month && month.days[selected]) || [];
      if (!evs.length) {
        details.appendChild(mk("p", "cal-empty", month ? (month.error ? "Events couldn’t be loaded." : "No events.") : "Loading…"));
        return;
      }
      var list = mk("ul", "cal-events");
      evs.forEach(function (e) {
        var li = mk("li", "cal-event");
        li.appendChild(mk("span", "cal-event-time", eventTime(e)));
        li.appendChild(mk("span", "cal-event-title", e.title || "(No title)"));
        list.appendChild(li);
      });
      details.appendChild(list);
    }

    function show(y, m, focus) {
      view = { y: y, m: m };
      load(y, m);
      draw(focus);
      // Warm the neighbours so flipping months is instant.
      setTimeout(function () {
        if (pop.hidden) return;
        load(m === 11 ? y + 1 : y, (m + 1) % 12);
        load(m === 0 ? y - 1 : y, (m + 11) % 12);
      }, 400);
    }

    // Below the pill, kept inside the viewport (16px from the edges on
    // phones, where the popover is at most 92vw wide).
    function place() {
      pop.style.left = "0px";
      var vw = document.documentElement.clientWidth || window.innerWidth;
      var a = anchor.getBoundingClientRect();
      var w = pop.offsetWidth;
      var margin = vw < 520 ? Math.max(4, (vw - w) / 2) : 8;
      var left = Math.min(Math.max(a.left, margin), vw - w - margin);
      pop.style.left = Math.round(left - a.left) + "px";
    }

    function open() {
      var n = new Date();
      selected = selected || todayKey();
      pop.hidden = false;
      btn.setAttribute("aria-expanded", "true");
      btn.classList.add("is-open");
      place();
      show(n.getFullYear(), n.getMonth(), true);
      document.addEventListener("pointerdown", outside, true);
      document.addEventListener("keydown", onKey, true);
      window.addEventListener("resize", place);
    }
    function close(refocus) {
      if (pop.hidden) return;
      pop.hidden = true;
      btn.setAttribute("aria-expanded", "false");
      btn.classList.remove("is-open");
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("keydown", onKey, true);
      window.removeEventListener("resize", place);
      if (refocus) btn.focus();
    }
    function outside(e) {
      if (!pop.contains(e.target) && !btn.contains(e.target)) close(false);
    }
    function onKey(e) {
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(true); }
    }

    btn.addEventListener("click", function () { if (pop.hidden) open(); else close(false); });
    prev.addEventListener("click", function () { show(view.m === 0 ? view.y - 1 : view.y, (view.m + 11) % 12, false); });
    next.addEventListener("click", function () { show(view.m === 11 ? view.y + 1 : view.y, (view.m + 1) % 12, false); });
    grid.addEventListener("click", function (e) {
      var b = e.target.closest(".cal-day[data-date]");
      if (!b) return;
      selected = b.dataset.date;
      grid.querySelectorAll(".cal-day[tabindex='0']").forEach(function (x) { x.tabIndex = -1; });
      b.tabIndex = 0;
      draw(false);
      var again = grid.querySelector('.cal-day[data-date="' + selected + '"]');
      if (again) again.focus();
    });
    // Arrow keys move between days (into the next or previous month at
    // the edges); Home/End go to the start or end of the week.
    grid.addEventListener("keydown", function (e) {
      var b = e.target.closest(".cal-day[data-date]");
      if (!b) return;
      var step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key];
      var p = b.dataset.date.split("-");
      var d = new Date(+p[0], +p[1] - 1, +p[2]);
      if (step) d.setDate(d.getDate() + step);
      else if (e.key === "Home") d.setDate(d.getDate() - (d.getDay() - firstDay + 7) % 7);
      else if (e.key === "End") d.setDate(d.getDate() + 6 - (d.getDay() - firstDay + 7) % 7);
      else return;
      e.preventDefault();
      var k = key(d.getFullYear(), d.getMonth(), d.getDate());
      if (d.getFullYear() !== view.y || d.getMonth() !== view.m) {
        view = { y: d.getFullYear(), m: d.getMonth() };
        load(view.y, view.m);
      }
      grid.querySelectorAll(".cal-day[tabindex='0']").forEach(function (x) { x.tabIndex = -1; });
      draw(false);
      var t = grid.querySelector('.cal-day[data-date="' + k + '"]');
      if (t) { grid.querySelectorAll(".cal-day").forEach(function (x) { x.tabIndex = -1; }); t.tabIndex = 0; t.focus(); }
    });
    // A bfcache restore shows the page as it was left: start closed.
    window.addEventListener("pageshow", function (e) { if (e.persisted) close(false); });
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", setupClock);
  else setupClock();
})();

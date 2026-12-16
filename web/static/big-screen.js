// The /big-screen wall display: clock, the Donetick people board and task
// list, timers (from the server and from the Linux Voice Assistant's
// feed), announcements, the Talk button, and the idle newspaper. No tokens
// ever reach this page.
(function () {
  "use strict";

  var body = document.body;
  var $ = function (id) { return document.getElementById(id); };
  // The server's clock minus ours, from event timestamps.
  var skew = 0;
  var now = function () { return Date.now() + skew; };
  var PERSON_IDLE = 3 * 60 * 1000; // back to Everyone after this long untouched
  var RING_LIMIT = 2 * 60 * 1000; // a ringing timer gives up after this
  var PALETTE = ["#f0a43a", "#8ec5ff", "#8fd694", "#ff9ec7", "#c9a7ff", "#ffd166", "#7fe0d4", "#ff8a65"];

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function plural(n, one, many) { return n + " " + (n === 1 ? one : (many || one + "s")); }

  // ---- Touch hardening ----------------------------------------------------
  // A wall tablet shouldn't pop up menus, select text, drag images or
  // pinch-zoom when little hands lean on it. Scrolling still works.
  (function harden() {
    var editable = function (t) { return t && t.closest && t.closest("input, textarea, select, [contenteditable]"); };
    ["contextmenu", "dragstart", "gesturestart", "gesturechange"].forEach(function (type) {
      document.addEventListener(type, function (e) { e.preventDefault(); }, { passive: false });
    });
    document.addEventListener("selectstart", function (e) { if (!editable(e.target)) e.preventDefault(); });
    document.addEventListener("wheel", function (e) { if (e.ctrlKey) e.preventDefault(); }, { passive: false });
    document.addEventListener("touchmove", function (e) { if (e.touches.length > 1) e.preventDefault(); }, { passive: false });
    document.documentElement.classList.add("bs-hardened");
  })();

  // ---- Clock and date ---------------------------------------------------
  var clock = $("bs-clock");
  var dateEl = $("bs-date");
  var hour12 = (function () {
    try {
      return new Intl.DateTimeFormat(undefined, { hour: "numeric" }).resolvedOptions().hour12 !== false;
    } catch (e) { return true; }
  })();

  function timeText(d) {
    var h = d.getHours(), m = String(d.getMinutes()).padStart(2, "0");
    return hour12 ? (h % 12 || 12) + ":" + m + " " + (h < 12 ? "AM" : "PM") : String(h).padStart(2, "0") + ":" + m;
  }

  function tickClock() {
    var d = new Date(now());
    var h = d.getHours();
    var m = String(d.getMinutes()).padStart(2, "0");
    clock.textContent = "";
    if (hour12) {
      clock.append(String(h % 12 || 12) + ":" + m);
      clock.append(el("span", "bs-ampm", h < 12 ? "AM" : "PM"));
    } else {
      clock.append(String(h).padStart(2, "0") + ":" + m);
    }
    clock.setAttribute("datetime", d.toISOString());
    dateEl.textContent = d.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric" });
  }

  // ---- People board and tasks ---------------------------------------------
  var taskList = $("bs-task-list");
  var taskNote = $("bs-tasks-note");
  var tasksFor = $("bs-tasks-for");
  var peopleEl = $("bs-people");
  var tiles = peopleEl ? Array.prototype.slice.call(peopleEl.querySelectorAll(".bs-person")) : [];
  var tasksOn = body.dataset.tasks === "1";
  var member = "all";
  var lastBoard = null; // the latest ?member=all answer, for the newspaper
  var loadingTasks = null;
  var taskRetry = null;
  var RING_C = 2 * Math.PI * 29;

  function note(e, text, error) {
    e.textContent = text || "";
    e.classList.toggle("is-error", !!error);
  }

  function initials(name) {
    var words = String(name || "").trim().split(/\s+/).filter(Boolean);
    if (!words.length) return "?";
    var s = Array.from(words[0])[0] + (words.length > 1 ? Array.from(words[words.length - 1])[0] : "");
    return s.toUpperCase();
  }

  tiles.forEach(function (tile, i) {
    var color = tile.dataset.color || (tile.dataset.member === "all" ? "#f6ead8" : PALETTE[(i - 1) % PALETTE.length]);
    tile.style.setProperty("--who", color);
    var ini = tile.querySelector("[data-role=initials]");
    if (ini) ini.textContent = initials(tile.dataset.name);
    var fill = tile.querySelector(".bs-ring-fill");
    fill.setAttribute("stroke-dasharray", RING_C.toFixed(1));
    fill.setAttribute("stroke-dashoffset", RING_C.toFixed(1));
    tile.addEventListener("click", function () {
      choose(tile.dataset.member === member && member !== "all" ? "all" : tile.dataset.member);
    });
  });

  function tileFor(id) {
    for (var i = 0; i < tiles.length; i++) if (tiles[i].dataset.member === id) return tiles[i];
    return null;
  }

  function memberName(id) {
    var t = tileFor(id);
    return t ? (t.dataset.name || "Everyone") : "Everyone";
  }

  function choose(id) {
    if (!tileFor(id)) id = "all";
    member = id;
    tiles.forEach(function (t) { t.setAttribute("aria-pressed", String(t.dataset.member === id)); });
    tasksFor.textContent = id === "all" ? "Everyone" : memberName(id) + "’s list";
    taskList.textContent = "";
    note(taskNote, "Loading tasks…");
    loadTasks();
  }

  function setRing(tile, done, total, open) {
    var frac = total > 0 ? done / total : (open === 0 ? 1 : 0);
    var fill = tile.querySelector(".bs-ring-fill");
    fill.setAttribute("stroke-dashoffset", (RING_C * (1 - frac)).toFixed(1));
    tile.classList.toggle("is-complete", total > 0 && done >= total);
    var count = tile.querySelector("[data-role=count]");
    if (total > 0) count.textContent = done >= total ? "All done today!" : done + " of " + total + " today";
    else count.textContent = open ? "None due today" : "All clear";
  }

  function renderPeople(people) {
    if (!peopleEl || !people) return;
    var sum = { done: 0, total: 0, open: 0 };
    people.forEach(function (p) {
      var tile = tileFor(p.id);
      if (!tile) return;
      var total = p.done_today + p.due_today;
      setRing(tile, p.done_today, total, p.open);
      sum.done += p.done_today; sum.total += total; sum.open += p.open;
      var pts = tile.querySelector("[data-role=points]");
      if (pts) {
        pts.hidden = p.points == null;
        pts.textContent = p.points == null ? "" : "★ " + p.points;
        pts.setAttribute("aria-label", p.points == null ? "" : plural(p.points, "point"));
      }
    });
    var all = tileFor("all");
    if (all) setRing(all, sum.done, sum.total, sum.open);
  }

  function renderTasks(data) {
    taskList.textContent = "";
    var tasks = data.tasks || [];
    switch (data.status) {
      case "unconfigured":
        note(taskNote, "Donetick isn’t set up yet. Connect it in Admin → Big Screen → Donetick.");
        return;
      case "loading":
        note(taskNote, "Loading tasks…");
        scheduleTasks(3000);
        return;
      case "error":
        note(taskNote, "Donetick isn’t answering right now. Trying again shortly." + (data.error ? " (" + data.error + ")" : ""), true);
        scheduleTasks(30000);
        return;
    }
    renderPeople(data.people);
    if (data.board_error) note(taskNote, "Admin note: " + data.board_error, true);
    if (!tasks.length) {
      note(taskNote, member === "all" ? "Nothing to do. Nice!" : "Nothing on " + memberName(member) + "’s list. Nice!");
      return;
    }
    var extra = (data.total || tasks.length) - tasks.length;
    if (!data.board_error) note(taskNote, extra > 0 ? "And " + extra + " more in Donetick." : "");
    tasks.forEach(function (t) {
      var li = el("li", "bs-task");
      li.dataset.id = t.id;
      if (t.who_color) li.style.setProperty("--who", t.who_color);
      var text = el("div");
      text.append(el("p", "bs-task-name", t.name));
      var meta = el("p", "bs-task-meta");
      if (t.due_label) {
        var due = el("time", t.overdue ? "is-overdue" : "", t.due_label);
        due.dateTime = t.due;
        meta.append(due);
      }
      if (t.who && member === "all") meta.append(el("span", "bs-who", t.who));
      if (meta.childNodes.length) text.append(meta);
      var done = el("button", "bs-done", "Done");
      done.type = "button";
      done.setAttribute("aria-label", "Mark “" + t.name + "” done");
      done.addEventListener("click", function () { complete(t, li, done); });
      li.append(text, done);
      taskList.append(li);
    });
  }

  function scheduleTasks(ms) {
    clearTimeout(taskRetry);
    taskRetry = setTimeout(loadTasks, ms);
  }

  function fetchTasks(who, signal) {
    return fetch("/api/big-screen/tasks?member=" + encodeURIComponent(who), { signal: signal, cache: "no-store" })
      .then(function (r) {
        if (r.status === 404 || r.status === 403) {
          // Turned off, fenced, or that person left the roster: start again.
          window.location.reload();
          return null;
        }
        return r.json();
      });
  }

  function loadTasks() {
    if (!tasksOn) return Promise.resolve();
    clearTimeout(taskRetry);
    if (loadingTasks) loadingTasks.abort();
    var ctl = new AbortController();
    loadingTasks = ctl;
    var asked = member;
    return fetchTasks(asked, ctl.signal)
      .then(function (data) {
        if (!data) return;
        if (asked === "all") lastBoard = data;
        renderTasks(data);
        if (data.status === "ok") scheduleTasks(60000);
      })
      .catch(function (e) {
        if (e.name === "AbortError") return;
        note(taskNote, "Can’t reach the dashboard. Trying again shortly.", true);
        scheduleTasks(15000);
      })
      .finally(function () { if (loadingTasks === ctl) loadingTasks = null; });
  }

  function complete(t, li, btn) {
    btn.disabled = true;
    btn.textContent = "…";
    fetch("/api/big-screen/tasks/" + encodeURIComponent(t.id) + "/complete", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      // Ticked off from someone's list: they get the credit and points.
      body: JSON.stringify(member === "all" ? {} : { member: member })
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (data) {
        if (!r.ok) throw new Error(data.error || "Couldn’t mark it done.");
        li.classList.add("is-done");
        setTimeout(loadTasks, 350);
      });
    }).catch(function (e) {
      btn.disabled = false;
      btn.textContent = "Done";
      note(taskNote, e.message, true);
    });
  }

  // ---- Timers ------------------------------------------------------------
  // Two sources: the server's hub (timers started here, by the webhook or
  // from the timer sheet; it tracks them) and the voice assistant's feed
  // ("lva:" ids; it only says when a timer starts, changes and rings, so
  // this page counts down itself). They show as chips in the header with a
  // ring that empties as the time runs out. The assistant plays its own
  // alarm, so only the hub's timers chime here.
  var hubTimers = [];
  var lvaTimers = {};
  var dismissed = {};
  var rang = {};
  var armed = {}; // hub timer id -> when its chip was tapped once (tap again to cancel)
  var chipsExpanded = 0; // until when every chip shows
  var CHIPS_SHOWN = 2;
  var CHIP_C = 2 * Math.PI * 14;
  var chips = $("bs-timer-chips");
  var chipEls = {};
  var moreChip = null;
  var ringing = $("bs-ringing");
  var ringingLabel = $("bs-ringing-label");
  var SVGNS = "http://www.w3.org/2000/svg";

  function fmt(ms) {
    var s = Math.max(0, Math.ceil(ms / 1000));
    var h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
    var mm = String(m).padStart(h ? 2 : 1, "0") + ":" + String(sec).padStart(2, "0");
    return h ? h + ":" + mm : mm;
  }

  function svg(tag, attrs) {
    var e = document.createElementNS(SVGNS, tag);
    Object.keys(attrs || {}).forEach(function (k) { e.setAttribute(k, attrs[k]); });
    return e;
  }

  function allTimers() {
    var t = now();
    var out = hubTimers.filter(function (tm) { return !dismissed[tm.id]; }).map(function (tm) {
      return { id: tm.id, label: tm.label, left: tm.ends - t, total: (tm.seconds || 1) * 1000, done: tm.ends <= t };
    });
    Object.keys(lvaTimers).forEach(function (id) {
      var tm = lvaTimers[id];
      if (tm.ringAt && Date.now() - tm.ringAt > RING_LIMIT) { delete lvaTimers[id]; return; }
      out.push({ id: id, label: tm.label, left: tm.ends - Date.now(), total: tm.total, done: !!tm.ringAt });
    });
    // Ringing first, then the soonest.
    out.sort(function (a, b) { return (b.done - a.done) || (a.left - b.left); });
    return out;
  }

  function makeChip(id) {
    var li = el("li", "bs-chip");
    var btn = el("button", "bs-chip-btn");
    btn.type = "button";
    var ring = svg("svg", { viewBox: "0 0 36 36", class: "bs-chip-ring", "aria-hidden": "true" });
    ring.append(svg("circle", { cx: 18, cy: 18, r: 14, class: "bs-chip-track" }),
      svg("circle", { cx: 18, cy: 18, r: 14, class: "bs-chip-fill", "stroke-dasharray": CHIP_C.toFixed(1) }));
    btn.append(ring, el("span", "bs-chip-label"), el("b", "bs-chip-time"));
    btn.addEventListener("click", function () { chipTapped(id); });
    li.append(btn);
    return li;
  }

  function chipTapped(id) {
    var tm = allTimers().filter(function (x) { return x.id === id; })[0];
    if (!tm) return;
    if (tm.done) { stopRinging(false); return; }
    if (id.indexOf("lva:") === 0) {
      armed[id] = Date.now(); // shows a hint: the assistant's own timers are cancelled by voice
      renderTimers();
      return;
    }
    if (armed[id] && Date.now() - armed[id] < 4000) {
      delete armed[id];
      fetch("/api/big-screen/timers/" + encodeURIComponent(id) + "/cancel", {
        method: "POST", headers: { "Content-Type": "application/json" }, body: "{}"
      }).catch(function () { /* the next timers event says how it went */ });
      return;
    }
    armed[id] = Date.now();
    renderTimers();
  }

  function renderTimers() {
    var list = allTimers();
    var ringingNow = [];
    var keep = {};
    var expanded = Date.now() < chipsExpanded;
    list.forEach(function (tm, i) {
      if (tm.done) {
        if (tm.id.indexOf("lva:") !== 0 && !rang[tm.id]) { rang[tm.id] = true; chime(); }
        ringingNow.push(tm);
      }
      keep[tm.id] = true;
      var li = chipEls[tm.id] || (chipEls[tm.id] = makeChip(tm.id));
      var isArmed = armed[tm.id] && Date.now() - armed[tm.id] < 4000;
      li.className = "bs-chip" + (tm.done ? " is-done" : "") + (isArmed ? " is-armed" : "");
      li.hidden = !expanded && i >= CHIPS_SHOWN && list.length > CHIPS_SHOWN + 1;
      li.querySelector(".bs-chip-label").textContent = tm.label;
      var time = tm.done ? "Done!" : fmt(tm.left);
      if (isArmed) time = tm.id.indexOf("lva:") === 0 ? "Ask the assistant" : "Cancel?";
      li.querySelector(".bs-chip-time").textContent = time;
      var frac = tm.done ? 0 : Math.max(0, Math.min(1, tm.left / (tm.total || 1)));
      li.querySelector(".bs-chip-fill").setAttribute("stroke-dashoffset", (CHIP_C * (1 - frac)).toFixed(1));
      li.querySelector("button").setAttribute("aria-label", tm.label + ": " + (tm.done ? "done, tap to stop" : fmt(tm.left) + " left" +
        (tm.id.indexOf("lva:") === 0 ? "" : ", tap twice to cancel")));
      if (chips.children[i] !== li) chips.insertBefore(li, chips.children[i] || null);
    });
    Object.keys(chipEls).forEach(function (id) {
      if (!keep[id]) { chipEls[id].remove(); delete chipEls[id]; delete armed[id]; }
    });
    var hiddenCount = list.length > CHIPS_SHOWN + 1 && !expanded ? list.length - CHIPS_SHOWN : 0;
    if (hiddenCount) {
      if (!moreChip) {
        moreChip = el("li", "bs-chip bs-chip-more");
        var mb = el("button", "bs-chip-btn");
        mb.type = "button";
        mb.addEventListener("click", function () { chipsExpanded = Date.now() + 10000; renderTimers(); });
        moreChip.append(mb);
      }
      moreChip.firstChild.textContent = "+" + hiddenCount + " more";
      chips.append(moreChip);
    } else if (moreChip) {
      moreChip.remove();
    }
    if (ringingNow.length) {
      ringingLabel.textContent = ringingNow.map(function (tm) { return tm.label; }).join(" · ");
      if (ringing.hidden) { ringing.hidden = false; closePaper(); }
    } else {
      ringing.hidden = true;
    }
    return list.length;
  }

  function stopRinging(fromFeed) {
    var t = now();
    hubTimers.forEach(function (tm) { if (tm.ends <= t) dismissed[tm.id] = true; });
    var any = false;
    Object.keys(lvaTimers).forEach(function (id) {
      if (lvaTimers[id].ringAt) { delete lvaTimers[id]; any = true; }
    });
    if (any && !fromFeed) feedSend("stop_timer_ringing");
    renderTimers();
  }
  $("bs-ringing-stop").addEventListener("click", function () { stopRinging(false); });

  // ---- Start a timer (the sheet) -------------------------------------------------
  // Two taps: a name if you like, then a length, and it starts. Or type the
  // minutes on the keypad.
  var tsheet = $("bs-timer-sheet");
  var ICONS = {
    Dinner: '<circle cx="24" cy="25" r="11"/><circle cx="24" cy="25" r="6"/><path d="M7 9v9a3 3 0 0 0 3 3v17M10 9v8M13 9v9a3 3 0 0 1-3 3M41 9c-3 2-4 6-4 11h4v18"/>',
    Bath: '<path d="M5 24h38v4a10 10 0 0 1-10 10H15A10 10 0 0 1 5 28z"/><path d="M10 24V12a4 4 0 0 1 8 0M14 38l-2 4M34 38l2 4"/><circle cx="26" cy="16" r="2"/><circle cx="32" cy="11" r="2.5"/><circle cx="34" cy="18" r="1.5"/>',
    Homework: '<path d="M10 5h20l8 8v30H10z"/><path d="M30 5v8h8M16 22h16M16 28h16M16 34h10"/>',
    Piano: '<rect x="5" y="12" width="38" height="25" rx="2"/><path d="M5 25h38M12 25v12M19 25v12M26 25v12M33 25v12M10 25V12M17 25V12M29 25V12M36 25V12"/>',
    Reading: '<path d="M4 12c7-3 13-2 20 3 7-5 13-6 20-3v26c-7-3-13-2-20 3-7-5-13-6-20-3z"/><path d="M24 15v26"/>',
    Bedtime: '<path d="M30 8a16 16 0 1 0 12 22A13 13 0 0 1 30 8z"/><path d="M39 5l1.5 3 3 1.5-3 1.5L39 14l-1.5-3-3-1.5 3-1.5z"/>',
    Laundry: '<rect x="9" y="5" width="30" height="38" rx="4"/><path d="M9 13h30"/><circle cx="24" cy="28" r="9"/><path d="M17 29c3-2 7 2 14-1"/><circle cx="15" cy="9" r="1"/><circle cx="20" cy="9" r="1"/>',
    "Tidy up": '<path d="M6 22h36l-4 20H10z"/><path d="M14 22l4-12h12l4 12M18 30h12"/>',
    Teeth: '<path d="M14 6c-6 0-8 6-7 12 1 5 3 7 4 13 1 5 2 11 5 11 3 0 3-9 8-9s5 9 8 9c3 0 4-6 5-11 1-6 3-8 4-13 1-6-1-12-7-12-4 0-6 2-10 2s-6-2-10-2z"/>',
    Dogs: '<ellipse cx="24" cy="32" rx="9" ry="7"/><circle cx="12" cy="22" r="4"/><circle cx="19" cy="13" r="4"/><circle cx="29" cy="13" r="4"/><circle cx="36" cy="22" r="4"/>'
  };
  var LENGTHS = [60, 180, 300, 600, 900, 1200, 1800, 2700, 3600, 7200];
  var tsName = "";
  var tsMinutes = "";

  function lengthLabel(sec) {
    if (sec >= 3600) { var h = sec / 3600; return [String(h), h === 1 ? "hour" : "hours"]; }
    return [String(sec / 60), "min"];
  }

  function pie(frac) {
    var g = svg("svg", { viewBox: "0 0 40 40", class: "bs-ts-clock", "aria-hidden": "true" });
    g.append(svg("circle", { cx: 20, cy: 20, r: 16, class: "bs-ts-face" }));
    if (frac >= 1) {
      g.append(svg("circle", { cx: 20, cy: 20, r: 16, class: "bs-ts-wedge" }));
    } else if (frac > 0) {
      var a = frac * 2 * Math.PI;
      var x = 20 + 16 * Math.sin(a), y = 20 - 16 * Math.cos(a);
      g.append(svg("path", { class: "bs-ts-wedge", d: "M20 20V4A16 16 0 " + (frac > 0.5 ? 1 : 0) + " 1 " + x.toFixed(2) + " " + y.toFixed(2) + "z" }));
    }
    g.append(svg("path", { class: "bs-ts-hand", d: "M20 20V5" }));
    return g;
  }

  function tsSay(text) { $("bs-ts-error").textContent = text || ""; }

  function startTimer(seconds) {
    tsSay("");
    return fetch("/api/big-screen/timers", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ seconds: seconds, label: tsName })
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (!r.ok) throw new Error(d.error || "Couldn’t start the timer.");
        closeSheet();
      });
    }).catch(function (e) {
      tsSay(e instanceof TypeError ? "Can’t reach the dashboard. Try again." : e.message);
    });
  }

  function showMinutes() {
    var n = parseInt(tsMinutes || "0", 10);
    $("bs-ts-minutes").textContent = String(n);
    var start = $("bs-ts-start");
    start.disabled = n <= 0;
    $("bs-ts-start-hint").textContent = n > 0 ? "a " + (n >= 60 && n % 60 === 0 ? plural(n / 60, "hour") : n + " min") + " timer" + (tsName ? " for " + tsName : "") : "type the minutes first";
  }

  function openSheet() {
    tsName = "";
    tsMinutes = "";
    tsheet.querySelectorAll("[data-name]").forEach(function (b) { b.setAttribute("aria-pressed", "false"); });
    showMinutes();
    tsSay("");
    tsheet.hidden = false;
    closePaper();
    $("bs-ts-close").focus();
  }
  function closeSheet() { if (tsheet) tsheet.hidden = true; }

  if (tsheet) {
    var names = $("bs-ts-names");
    Object.keys(ICONS).forEach(function (name) {
      var b = el("button", "bs-ts-name");
      b.type = "button";
      b.dataset.name = name;
      b.setAttribute("aria-pressed", "false");
      var icon = el("span", "bs-ts-icon");
      icon.innerHTML = '<svg viewBox="0 0 48 48" aria-hidden="true">' + ICONS[name] + "</svg>"; // fixed markup above
      b.append(icon, el("span", "", name));
      b.addEventListener("click", function () {
        var on = tsName !== name;
        tsName = on ? name : "";
        names.querySelectorAll("[data-name]").forEach(function (o) { o.setAttribute("aria-pressed", String(on && o === b)); });
        showMinutes();
      });
      names.append(b);
    });
    var lengths = $("bs-ts-lengths");
    LENGTHS.forEach(function (sec) {
      var b = el("button", "bs-ts-length");
      b.type = "button";
      b.dataset.seconds = sec;
      var l = lengthLabel(sec);
      var txt = el("span", "bs-ts-len");
      txt.append(el("b", "", l[0]), " " + l[1]);
      b.append(pie(Math.min(1, sec / 3600)), txt);
      b.addEventListener("click", function () { startTimer(sec); });
      lengths.append(b);
    });
    $("bs-ts-keys").addEventListener("click", function (e) {
      var k = e.target.closest("[data-key]");
      if (!k) return;
      var key = k.dataset.key;
      if (key === "clear") tsMinutes = "";
      else if (key === "back") tsMinutes = tsMinutes.slice(0, -1);
      else if (tsMinutes.length < 4 && parseInt(tsMinutes + key, 10) <= 1440) tsMinutes = (tsMinutes + key).replace(/^0+/, "");
      showMinutes();
    });
    $("bs-ts-start").addEventListener("click", function () {
      var n = parseInt(tsMinutes || "0", 10);
      if (n > 0) startTimer(n * 60);
    });
    $("bs-ts-close").addEventListener("click", closeSheet);
    tsheet.addEventListener("click", function (e) { if (e.target === tsheet) closeSheet(); });
    $("bs-timer-add").addEventListener("click", openSheet);
  }

  // A soft two-note chime when a timer rings (if the browser allows audio).
  var audio = null;
  function chime() {
    try {
      audio = audio || new (window.AudioContext || window.webkitAudioContext)();
      [660, 880].forEach(function (f, i) {
        var o = audio.createOscillator(), g = audio.createGain();
        var at = audio.currentTime + i * 0.35;
        o.frequency.value = f;
        g.gain.setValueAtTime(0.0001, at);
        g.gain.exponentialRampToValueAtTime(0.25, at + 0.03);
        g.gain.exponentialRampToValueAtTime(0.0001, at + 0.6);
        o.connect(g).connect(audio.destination);
        o.start(at);
        o.stop(at + 0.65);
      });
    } catch (e) { /* no audio */ }
  }

  // ---- Announcements -------------------------------------------------------
  var announce = $("bs-announce");
  var announceText = $("bs-announce-text");
  var announceTimer = null;
  var lastAnnouncement = null;
  function showAnnouncement(text, seconds) {
    announceText.textContent = text;
    lastAnnouncement = { text: text, at: new Date(now()) };
    announce.hidden = false;
    closePaper();
    clearTimeout(announceTimer);
    announceTimer = setTimeout(function () { announce.hidden = true; }, (seconds || 12) * 1000);
  }
  announce.addEventListener("click", function () { announce.hidden = true; });

  // ---- Voice state, transcript and the Talk button ----------------------------
  var talk = $("bs-talk");
  var talkState = $("bs-talk-state");
  var transcript = $("bs-transcript");
  var said = $("bs-said");
  var reply = $("bs-reply");
  var labels = { idle: "Ready", listening: "Listening…", thinking: "Thinking…", speaking: "Speaking…" };
  // How long each state may go quiet before the page gives up on it.
  var watchdog = { listening: 15000, thinking: 60000, speaking: 60000 };
  var canTalk = body.dataset.talk === "1";
  var voice = "idle";
  var stateReset = null;
  var transcriptHide = null;

  function setVoice(state, label) {
    if (!labels[state]) return;
    voice = state;
    talk.dataset.state = state;
    if (!talk.disabled) talkState.textContent = label || labels[state];
    clearTimeout(stateReset);
    if (watchdog[state]) stateReset = setTimeout(function () { setVoice("idle"); }, watchdog[state]);
    clearTimeout(transcriptHide);
    if (state === "idle" && !transcript.hidden) {
      transcriptHide = setTimeout(function () { transcript.hidden = true; }, 8000);
    }
    if (state !== "idle") closePaper();
  }

  function showTranscript(who, text) {
    if (!text) return;
    if (who === said) { said.textContent = ""; reply.textContent = ""; }
    who.textContent = text;
    transcript.hidden = false;
    clearTimeout(transcriptHide);
  }

  // The Linux Voice Assistant's feed: {"event": "...", "data": {...}}
  // frames; commands go back as {"command": "..."}. On connect it sends a
  // snapshot and replays its last state, so run events in the first
  // second after a snapshot are old news.
  var ws = null;
  var wsURL = body.dataset.voiceWs;
  var wsDelay = 2000;
  var settleUntil = 0;
  var cancelledAt = 0;

  function feedSend(command) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ command: command }));
      return true;
    }
    return false;
  }

  function lvaTimer(d, ringingNow) {
    if (!d || d.id == null) return;
    var id = "lva:" + d.id;
    var left = Number(d.seconds_left);
    if (!isFinite(left)) left = Number(d.total_seconds) || 0;
    var prev = lvaTimers[id];
    lvaTimers[id] = {
      label: String(d.name || (prev && prev.label) || "Timer").slice(0, 60),
      ends: Date.now() + Math.max(0, left) * 1000,
      total: Math.max(1, Number(d.total_seconds) || left) * 1000,
      ringAt: ringingNow ? (prev && prev.ringAt) || Date.now() : 0
    };
  }

  function onFeed(msg) {
    var d = msg.data || {};
    var settling = Date.now() < settleUntil;
    switch (msg.event) {
      case "snapshot":
        settleUntil = Date.now() + 1000;
        if (Array.isArray(d.timers)) {
          lvaTimers = {};
          d.timers.forEach(function (t) { lvaTimer(t, !!t.ringing); });
        }
        if (d.muted) talkState.textContent = "Microphone muted";
        break;
      case "wake_word_detected":
      case "listening":
        if (settling) break;
        stopRinging(true); // a ringing timer stops when you talk to it
        said.textContent = ""; reply.textContent = "";
        setVoice("listening");
        break;
      case "stt_text":
        if (!settling) showTranscript(said, d.text);
        break;
      case "thinking":
        if (!settling) setVoice("thinking");
        break;
      case "tts_text":
        if (!settling) showTranscript(reply, d.text);
        break;
      case "tts_speaking":
        if (!settling) setVoice("speaking");
        break;
      case "tts_finished":
      case "idle":
        // The idle that follows cancelling a timer doesn't stop a ring.
        if (Date.now() - cancelledAt > 1500) stopRinging(true);
        setVoice("idle");
        break;
      case "pipeline_error":
        setVoice("idle", "Sorry, I didn’t catch that");
        break;
      case "muted":
        talkState.textContent = d.muted === false ? labels[voice] : "Microphone muted";
        break;
      case "disconnected":
        setVoice("idle", "Voice assistant offline");
        break;
      case "timer_ticking":
        lvaTimer(d, false);
        break;
      case "timer_updated":
        if (Number(d.seconds_left) <= 0) {
          delete lvaTimers["lva:" + d.id];
          cancelledAt = Date.now();
        } else {
          lvaTimer(d, false);
        }
        break;
      case "timer_ringing":
        lvaTimer(d, true);
        break;
    }
    renderTimers();
  }

  function connectWS() {
    if (!wsURL) return;
    try { ws = new WebSocket(wsURL); } catch (e) { return; }
    ws.addEventListener("open", function () { wsDelay = 2000; talk.disabled = false; setVoice("idle"); });
    ws.addEventListener("message", function (e) {
      var msg = null;
      try { msg = JSON.parse(e.data); } catch (err) { /* not a feed frame */ }
      if (msg && typeof msg === "object" && typeof msg.event === "string") onFeed(msg);
    });
    ws.addEventListener("close", function () {
      ws = null;
      // Its timers can't be followed while it's away.
      lvaTimers = {};
      renderTimers();
      if (!canTalk) { talk.disabled = true; talkState.textContent = "Voice assistant offline"; }
      setTimeout(connectWS, wsDelay);
      wsDelay = Math.min(wsDelay * 2, 60000);
    });
  }

  talk.addEventListener("click", function () {
    if (ws && ws.readyState === WebSocket.OPEN) {
      if (voice === "idle") {
        feedSend("start_listening");
        setVoice("listening");
      } else {
        feedSend("cancel_run");
        setVoice("idle");
      }
      return;
    }
    if (!canTalk) return;
    setVoice("listening");
    fetch("/api/big-screen/voice/talk", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" })
      .then(function (r) {
        if (r.status === 429) return;
        if (!r.ok) throw new Error();
      })
      .catch(function () { setVoice("idle", "The assistant didn’t answer"); });
  });

  // ---- The Note ---------------------------------------------------------------
  // The family's handwritten note: written with a finger on the full-screen
  // board, shown small on its card. Each line is saved when the finger
  // lifts. Points run 0–1000 across and down the sheet, so every screen
  // draws the same note.
  var noteOn = body.dataset.note === "1";
  var noteBoard = $("bs-noteboard");
  var noteCanvas = $("bs-nb-canvas");
  var miniCanvas = $("bs-note-mini");
  var NOTE_W = 1296; // the sheet's design width: pen sizes are in its pixels
  var NOTE_H = 792;
  var PEN_PX = { 1: 5, 2: 10, 3: 20 };
  var ERASER_PX = { 1: 28, 2: 56, 3: 104 };
  var INKS = [["black", "Black", "#1f1a14"], ["blue", "Blue", "#1f4fbf"], ["red", "Red", "#c0392b"], ["green", "Green", "#2e7d32"], ["gold", "Gold", "#b7860b"]];
  var INK = {};
  INKS.forEach(function (i) { INK[i[0]] = i[2]; });
  var noteState = { strokes: [], rev: 0 };
  var noteQueue = [];
  var noteSending = false;
  var pen = "blue", penWidth = 2;
  var live = null; // the line under the finger
  var clearOffer = null; // {id, until}
  var clearTimer = null;
  var noteStatus = $("bs-nb-status");

  function noteId() {
    var a = new Uint8Array(9);
    (window.crypto || {}).getRandomValues ? window.crypto.getRandomValues(a) : a.forEach(function (_, i) { a[i] = Math.random() * 256; });
    return Array.from(a, function (b) { return (b % 36).toString(36); }).join("");
  }

  function fitCanvas(c) {
    var r = c.getBoundingClientRect();
    var dpr = window.devicePixelRatio || 1;
    var w = Math.max(1, Math.round(r.width * dpr)), h = Math.max(1, Math.round(r.height * dpr));
    if (c.width !== w || c.height !== h) { c.width = w; c.height = h; }
    return { w: w, h: h };
  }

  function strokeStyle(ctx, st, size) {
    var scale = size.w / NOTE_W;
    ctx.globalCompositeOperation = st.c === "erase" ? "destination-out" : "source-over";
    ctx.strokeStyle = ctx.fillStyle = st.c === "erase" ? "#000" : INK[st.c] || INK.black;
    ctx.lineWidth = Math.max(1, (st.c === "erase" ? ERASER_PX : PEN_PX)[st.w] * scale);
    ctx.lineCap = "round";
    ctx.lineJoin = "round";
  }

  function pt(p, size) { return [(size.x || 0) + p[0] / 1000 * size.w, (size.y || 0) + p[1] / 1000 * size.h]; }

  // The little copy on the card keeps the board's shape, whatever the card's.
  function letterbox(size) {
    var want = NOTE_W / NOTE_H;
    if (size.w / size.h > want) {
      var w = size.h * want;
      return { w: w, h: size.h, x: (size.w - w) / 2, y: 0 };
    }
    var h = size.w / want;
    return { w: size.w, h: h, x: 0, y: (size.h - h) * 0.4 };
  }

  function paintStroke(ctx, st, size, from) {
    strokeStyle(ctx, st, size);
    var ps = st.p;
    var start = Math.max(0, (from || 0) - 1);
    if (ps.length === 1) {
      var q = pt(ps[0], size);
      ctx.beginPath();
      ctx.arc(q[0], q[1], ctx.lineWidth / 2, 0, 2 * Math.PI);
      ctx.fill();
      return;
    }
    ctx.beginPath();
    var p0 = pt(ps[start], size);
    ctx.moveTo(p0[0], p0[1]);
    for (var i = start + 1; i < ps.length; i++) {
      var p1 = pt(ps[i], size);
      ctx.lineTo(p1[0], p1[1]);
    }
    ctx.stroke();
  }

  function paintAll(c, strokes, extra) {
    if (!c) return;
    var size = fitCanvas(c);
    var ctx = c.getContext("2d");
    ctx.globalCompositeOperation = "source-over";
    ctx.clearRect(0, 0, size.w, size.h);
    if (c === miniCanvas) size = letterbox(size);
    strokes.forEach(function (st) { paintStroke(ctx, st, size); });
    if (extra) paintStroke(ctx, extra, size);
  }

  function renderNote() {
    var has = noteState.strokes.length > 0;
    var slip = $("bs-note-open");
    if (slip) {
      slip.dataset.note = has ? "written" : "none";
      slip.setAttribute("aria-label", has ? "The Note: tap to read and write on it" : "No note yet: tap to leave one");
      $("bs-note-empty").hidden = has;
      $("bs-note-foot").textContent = has ? "Tap to write" : "+ Leave a note";
      paintAll(miniCanvas, noteState.strokes);
    }
    if (noteBoard && !noteBoard.hidden) paintAll(noteCanvas, noteState.strokes, live);
    if (noteBoard) {
      $("bs-nb-undo").textContent = clearOffer ? "↶ Bring it back" : "↶ Undo";
      $("bs-nb-undo").disabled = !clearOffer && !noteState.strokes.length;
      $("bs-nb-clear").disabled = !noteState.strokes.length;
    }
  }

  function loadNote() {
    if (!noteOn) return;
    fetch("/api/big-screen/note", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (d) {
        if (d && !noteQueue.length && !live && d.rev >= noteState.rev) {
          noteState = { strokes: d.strokes || [], rev: d.rev };
          renderNote();
        }
      })
      .catch(function () { /* tried again on the next change or visit */ });
  }

  // Changes go to the server one at a time, in order; a failed one is
  // tried again (the server ignores a change it already has).
  function sendNote(op) {
    noteQueue.push(op);
    pumpNote();
  }
  function pumpNote() {
    if (noteSending || !noteQueue.length) return;
    noteSending = true;
    fetch("/api/big-screen/note", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(noteQueue[0]) })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (r.status === 413 || r.status === 400) {
            noteQueue.shift(); // refused for good: show the server's note
            noteStatus.textContent = d.error || "That line couldn’t be saved.";
            if (!noteQueue.length) { noteState = { strokes: d.strokes || noteState.strokes, rev: noteState.rev }; loadNote(); }
            return;
          }
          if (!r.ok) throw new Error(d.error);
          noteQueue.shift();
          if (noteStatus.textContent === "Not saved yet: trying again…") noteStatus.textContent = "";
          if (!noteQueue.length && !live) { noteState = { strokes: d.strokes || [], rev: d.rev }; renderNote(); }
        });
      })
      .catch(function () {
        noteStatus.textContent = "Not saved yet: trying again…";
        return new Promise(function (res) { setTimeout(res, 3000); });
      })
      .then(function () { noteSending = false; pumpNote(); });
  }

  function notePoint(e, rect) {
    var x = Math.round((e.clientX - rect.left) / rect.width * 1000);
    var y = Math.round((e.clientY - rect.top) / rect.height * 1000);
    return [Math.max(0, Math.min(1000, x)), Math.max(0, Math.min(1000, y))];
  }

  if (noteBoard) {
    var sheetEl = $("bs-nb-sheet");
    var inks = $("bs-nb-inks");
    INKS.concat([["erase", "Eraser", ""]]).forEach(function (i) {
      var b = el("button", "bs-nb-pen" + (i[0] === "erase" ? " is-eraser" : ""));
      b.type = "button";
      b.dataset.pen = i[0];
      if (i[2]) b.style.setProperty("--ink", i[2]);
      b.setAttribute("aria-pressed", String(i[0] === pen));
      b.append(el("span", "bs-nb-dot"), el("span", "", i[1]));
      b.addEventListener("click", function () {
        pen = i[0];
        inks.querySelectorAll("[data-pen]").forEach(function (o) { o.setAttribute("aria-pressed", String(o === b)); });
      });
      inks.append(b);
    });
    var widths = $("bs-nb-widths");
    [[1, "Fine"], [2, "Medium"], [3, "Bold"]].forEach(function (wd) {
      var b = el("button", "bs-nb-width");
      b.type = "button";
      b.dataset.width = wd[0];
      b.setAttribute("aria-pressed", String(wd[0] === penWidth));
      var bar = el("span", "bs-nb-bar-line");
      bar.style.height = PEN_PX[wd[0]] * 0.6 + 2 + "px";
      b.append(bar, el("span", "", wd[1]));
      b.addEventListener("click", function () {
        penWidth = wd[0];
        widths.querySelectorAll("[data-width]").forEach(function (o) { o.setAttribute("aria-pressed", String(o === b)); });
      });
      widths.append(b);
    });

    var rect = null, ctx = null, size = null;
    sheetEl.addEventListener("pointerdown", function (e) {
      if (e.pointerType === "mouse" && e.button !== 0) return;
      if (live) return; // one finger writes at a time
      e.preventDefault();
      sheetEl.setPointerCapture(e.pointerId);
      rect = sheetEl.getBoundingClientRect();
      size = fitCanvas(noteCanvas);
      ctx = noteCanvas.getContext("2d");
      live = { id: noteId(), p: [notePoint(e, rect)], c: pen, w: penWidth, pointer: e.pointerId };
      paintStroke(ctx, live, size);
    });
    sheetEl.addEventListener("pointermove", function (e) {
      if (!live || e.pointerId !== live.pointer) return;
      var evs = e.getCoalescedEvents ? e.getCoalescedEvents() : [e];
      if (!evs.length) evs = [e];
      var from = live.p.length;
      evs.forEach(function (ce) {
        if (live.p.length >= 2000) return;
        var q = notePoint(ce, rect), last = live.p[live.p.length - 1];
        if (q[0] !== last[0] || q[1] !== last[1]) live.p.push(q);
      });
      if (live.p.length > from) paintStroke(ctx, live, size, from);
    });
    function lift(e) {
      if (!live || e.pointerId !== live.pointer) return;
      var st = { id: live.id, p: live.p, c: live.c, w: live.w };
      live = null;
      noteState.strokes.push(st);
      endClearOffer();
      sendNote({ op: "stroke", stroke: st });
      lastTouch = Date.now();
      renderNote();
    }
    sheetEl.addEventListener("pointerup", lift);
    sheetEl.addEventListener("pointercancel", lift);

    $("bs-nb-undo").addEventListener("click", function () {
      if (clearOffer) {
        var id = clearOffer.id;
        noteState.strokes = clearOffer.was.concat(noteState.strokes);
        endClearOffer();
        sendNote({ op: "unclear", id: id });
        noteStatus.textContent = "The note is back.";
      } else if (noteState.strokes.length) {
        var last = noteState.strokes.pop();
        sendNote({ op: "undo", id: last.id });
      }
      renderNote();
    });
    $("bs-nb-clear").addEventListener("click", function () {
      if (!noteState.strokes.length) return;
      var id = noteId();
      clearOffer = { id: id, was: noteState.strokes, until: Date.now() + 30000 };
      noteState.strokes = [];
      sendNote({ op: "clear", id: id });
      noteStatus.textContent = "Cleared. “Bring it back” undoes it for 30 seconds.";
      clearTimeout(clearTimer);
      clearTimer = setTimeout(function () { endClearOffer(); renderNote(); }, 30000);
      renderNote();
    });
    $("bs-nb-close").addEventListener("click", closeNote);
    $("bs-note-open").addEventListener("click", openNote);
    window.addEventListener("resize", function () { renderNote(); });
  }

  function endClearOffer() {
    if (!clearOffer) return;
    clearOffer = null;
    clearTimeout(clearTimer);
    if (/^Cleared/.test(noteStatus.textContent)) noteStatus.textContent = "";
  }

  function openNote() {
    noteStatus.textContent = "";
    noteBoard.hidden = false;
    closePaper();
    requestAnimationFrame(renderNote);
    loadNote();
  }
  function closeNote() {
    if (!noteBoard || noteBoard.hidden) return;
    noteBoard.hidden = true;
    live = null;
    endClearOffer();
    renderNote();
  }

  // ---- The picture of the day (Immich) ----------------------------------------------
  var photoOn = body.dataset.photo === "1";
  var photoMeta = null;

  function photoCaption(m) {
    var bits = [];
    if (m.taken) {
      var d = new Date(m.taken + "T12:00:00");
      bits.push("Taken " + d.toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" }));
    }
    if (m.place) bits.push(m.place);
    return bits.join(" · ");
  }

  function loadPhoto() {
    if (!photoOn) return;
    fetch("/api/big-screen/photo", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (m) {
        if (!m) return;
        photoMeta = m.status === "ok" ? m : null;
        var img = $("bs-photo-img"), noteEl = $("bs-photo-note");
        if (!img) return;
        if (photoMeta) {
          if (img.getAttribute("src") !== m.url) img.src = m.url;
          img.alt = "Today’s picture" + (m.place ? ", " + m.place : "");
          img.hidden = false;
          $("bs-photo-cap").textContent = photoCaption(m);
          noteEl.textContent = "";
        } else {
          img.hidden = true;
          noteEl.textContent = "No picture today." + (m.error ? " (" + m.error + ")" : "");
        }
      })
      .catch(function () { /* tried again later */ });
  }

  // ---- The newspaper ------------------------------------------------------------
  // After a while untouched the wall turns into a morning paper made from
  // the day's chores, points and timers. A tap anywhere brings the wall back.
  var paper = $("bs-paper");
  var sheet = $("bs-paper-sheet");
  var paperMinutes = parseInt(body.dataset.newspaper, 10) || 0;
  var lastTouch = Date.now();
  var drift = null;

  function paperName() {
    var t = String(body.dataset.title || "").trim().replace(/^the\s+/i, "");
    return "The Daily " + (t || "Outpost");
  }

  function dayOfYear(d) {
    return Math.floor((d - new Date(d.getFullYear(), 0, 0)) / 86400000);
  }

  function section(title) {
    var s = el("section", "bs-paper-col");
    s.append(el("h3", "bs-paper-kicker", title));
    return s;
  }

  function buildPaper(data) {
    var d = new Date(now());
    var people = (data && data.people) || [];
    var tasks = (data && data.tasks) || [];
    var ok = data && data.status === "ok";
    sheet.textContent = "";

    var head = el("header", "bs-paper-head");
    head.append(el("p", "bs-paper-ears", "Wall edition · Free to all residents"));
    head.append(el("h2", "bs-paper-name", paperName()));
    var line = el("p", "bs-paper-dateline");
    [d.toLocaleDateString(undefined, { weekday: "long", year: "numeric", month: "long", day: "numeric" }),
      "Vol. " + d.getFullYear() + ", No. " + dayOfYear(d),
      "Printed " + timeText(d)].forEach(function (s) { line.append(el("span", "", s)); });
    head.append(line);
    sheet.append(head);

    var done = 0, due = 0;
    people.forEach(function (p) { done += p.done_today; due += p.due_today; });
    if (!people.length && data) done = data.done_today || 0;
    var overdue = tasks.filter(function (t) { return t.overdue; }).length;
    var headline, deck = "";
    if (!ok) headline = "No chores on the wire today";
    else if (!people.length) headline = tasks.length ? plural(data.total || tasks.length, "chore") + " on the board" : "Nothing on the board. Enjoy it.";
    else if (due === 0 && done > 0) headline = "All caught up: " + plural(done, "chore") + " done today";
    else if (due === 0) headline = "A quiet day on the chore front";
    else if (done === 0) headline = plural(due, "chore") + " due today, and the day is young";
    else headline = done + " done, " + due + " to go";
    var top = people.reduce(function (m, p) { return Math.max(m, p.done_today); }, 0);
    var leaders = people.filter(function (p) { return top > 0 && p.done_today === top; }).map(function (p) { return p.name; });
    var rich = people.filter(function (p) { return p.points != null; }).sort(function (a, b) { return b.points - a.points; })[0];
    if (leaders.length === 1) deck = leaders[0] + " leads the house with " + plural(top, "job") + " finished.";
    else if (leaders.length > 1) deck = leaders.slice(0, -1).join(", ") + " and " + leaders[leaders.length - 1] + " share the lead with " + plural(top, "job") + " each.";
    else if (rich && rich.points > 0) deck = rich.name + " tops the points table with " + plural(rich.points, "point") + ".";
    if (overdue) deck += (deck ? " " : "") + plural(overdue, "chore is", "chores are") + " overdue.";

    var lead = el("section", "bs-paper-lead");
    if (photoMeta) {
      // The picture of the day leads the paper.
      var fig = el("figure", "bs-paper-photo");
      var img = el("img");
      img.src = photoMeta.url;
      img.alt = "Today’s picture" + (photoMeta.place ? ", " + photoMeta.place : "");
      var cap = el("figcaption", "", "");
      cap.append(el("b", "", "Picture of the day"));
      var c = photoCaption(photoMeta);
      if (c) cap.append(" · " + c);
      fig.append(img, cap);
      lead.append(fig);
      lead.classList.add("has-photo");
    } else {
      lead.append(el("h1", "bs-paper-headline", headline));
    }
    if (deck) lead.append(el("p", "bs-paper-deck", deck));
    sheet.append(lead);

    var cols = el("div", "bs-paper-cols");

    var todo = section("Still to do");
    if (!tasks.length) todo.append(el("p", "bs-paper-quiet", ok ? "Not a single chore waiting." : "Donetick hasn’t sent today’s list."));
    var groups = {}, order = [];
    tasks.forEach(function (t) {
      var who = t.who || "Anyone";
      if (!groups[who]) { groups[who] = []; order.push(who); }
      groups[who].push(t);
    });
    order.forEach(function (who) {
      todo.append(el("h4", "bs-paper-who", who));
      var ul = el("ul", "bs-paper-list");
      groups[who].slice(0, 4).forEach(function (t) {
        var li = el("li", t.overdue ? "is-overdue" : "", t.name);
        if (t.due_label) li.append(el("span", "bs-paper-due", " · " + t.due_label));
        ul.append(li);
      });
      if (groups[who].length > 4) ul.append(el("li", "bs-paper-more", "…and " + (groups[who].length - 4) + " more"));
      todo.append(ul);
    });
    cols.append(todo);

    var donecol = section("Done today");
    var anyDone = false;
    people.forEach(function (p) {
      if (!p.done_today) return;
      anyDone = true;
      donecol.append(el("h4", "bs-paper-who", p.name + " · " + p.done_today));
      var ul = el("ul", "bs-paper-list");
      (p.done_names || []).forEach(function (n) { ul.append(el("li", "is-done", n)); });
      if (ul.childNodes.length) donecol.append(ul);
    });
    if (!anyDone) donecol.append(el("p", "bs-paper-quiet", "Nothing ticked off yet. The day is young."));
    cols.append(donecol);

    var side = section("Points table");
    var ranked = people.filter(function (p) { return p.points != null; }).sort(function (a, b) { return b.points - a.points; });
    if (ranked.length) {
      var table = el("ol", "bs-paper-table");
      ranked.forEach(function (p) {
        var li = el("li");
        li.append(el("span", "", p.name), el("b", "", String(p.points)));
        table.append(li);
      });
      side.append(table);
    } else {
      side.append(el("p", "bs-paper-quiet", "No standings today."));
    }
    var running = allTimers().filter(function (t) { return !t.done; });
    if (running.length) {
      side.append(el("h3", "bs-paper-kicker", "On the clock"));
      var tl = el("ul", "bs-paper-list");
      running.forEach(function (t) { tl.append(el("li", "", t.label + " · " + fmt(t.left) + " left")); });
      side.append(tl);
    }
    if (lastAnnouncement) {
      side.append(el("h3", "bs-paper-kicker", "Notice board"));
      var q = el("blockquote", "bs-paper-notice", "“" + lastAnnouncement.text + "”");
      q.append(el("span", "", "Posted " + timeText(lastAnnouncement.at)));
      side.append(q);
    }
    cols.append(side);
    sheet.append(cols);

    sheet.append(el("footer", "bs-paper-foot", "Tap anywhere to go back to the wall"));
  }

  function openPaper() {
    if (!paper.hidden) return;
    var show = function (data) {
      buildPaper(data);
      transcript.hidden = true;
      paper.hidden = false;
      paper.scrollTop = 0;
      body.classList.add("bs-paper-on");
      // Shift the page a little now and then, against screen burn-in.
      clearInterval(drift);
      drift = setInterval(function () {
        sheet.style.transform = "translate(" + Math.round(Math.random() * 16 - 8) + "px," + Math.round(Math.random() * 12 - 6) + "px)";
      }, 60000);
    };
    if (!tasksOn) { show(null); return; }
    fetchTasks("all").then(function (data) {
      if (data) { lastBoard = data; show(data); }
    }).catch(function () { show(lastBoard); });
  }

  function closePaper() {
    if (paper.hidden) return;
    paper.hidden = true;
    body.classList.remove("bs-paper-on");
    clearInterval(drift);
  }

  $("bs-paper-open").addEventListener("click", function (e) { e.stopPropagation(); openPaper(); });

  ["pointerdown", "keydown", "wheel"].forEach(function (type) {
    document.addEventListener(type, function (e) {
      lastTouch = Date.now();
      if (!paper.hidden && type !== "wheel") {
        e.preventDefault();
        e.stopPropagation();
        closePaper();
      }
    }, { capture: true, passive: false });
  });

  function idleCheck() {
    var idle = Date.now() - lastTouch;
    if (member !== "all" && idle > PERSON_IDLE) choose("all");
    if (idle > PERSON_IDLE && !live) { closeNote(); closeSheet(); }
    if (paperMinutes > 0 && idle > paperMinutes * 60000 && paper.hidden && announce.hidden &&
        ringing.hidden && voice === "idle" && !document.hidden &&
        (!noteBoard || noteBoard.hidden) && (!tsheet || tsheet.hidden)) {
      openPaper();
    }
  }

  // ---- Live events (SSE) -------------------------------------------------
  var conn = $("bs-conn");
  var connText = $("bs-conn-text");
  function setConn(state, text) {
    conn.dataset.state = state;
    connText.textContent = text;
  }

  function onEvent(e) {
    var ev;
    try { ev = JSON.parse(e.data); } catch (err) { return; }
    if (ev.now) skew = ev.now - Date.now();
    switch (ev.type) {
      case "timers":
        hubTimers = (ev.timers || []).map(function (t) { return { id: t.id, label: t.label, ends: t.ends, seconds: t.seconds }; });
        renderTimers();
        break;
      case "announce":
        showAnnouncement(ev.text, ev.seconds);
        break;
      case "refresh":
        if (ev.target === "page") window.location.reload();
        else loadTasks();
        break;
      case "voice_state":
        setVoice(ev.state);
        break;
      case "note":
        if (ev.rev !== noteState.rev) loadNote();
        break;
    }
  }

  var es = null;
  function connectEvents() {
    if (!window.EventSource) { setConn("offline", "Live updates aren’t supported here"); return; }
    es = new EventSource("/api/big-screen/events");
    es.addEventListener("open", function () { setConn("live", "Live updates on"); });
    es.addEventListener("message", onEvent);
    es.addEventListener("error", function () {
      setConn("offline", "Reconnecting…");
      if (es.readyState === EventSource.CLOSED) {
        // e.g. the Big Screen was turned off (404): check again later.
        setTimeout(function () { window.location.reload(); }, 30000);
      }
    });
  }

  // ---- Start --------------------------------------------------------------
  tickClock();
  setInterval(function () { tickClock(); renderTimers(); }, 1000);
  setInterval(idleCheck, 10000);
  renderTimers();
  loadTasks();
  loadNote();
  renderNote();
  loadPhoto();
  setInterval(loadPhoto, 15 * 60 * 1000);
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") { closeSheet(); closeNote(); }
  });
  connectEvents();
  connectWS();
  // Coming back to a sleeping tablet: catch up straight away.
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { tickClock(); loadTasks(); loadNote(); loadPhoto(); }
  });
})();

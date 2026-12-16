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
    dateEl.textContent = d.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric", year: "numeric" });
    // The front page's dateline: Vol. (years since 2000, in Roman
    // numerals) and No. (the day of the year), and the edition.
    var ed = edition(h);
    setText("np-vol", "Vol. " + roman(d.getFullYear() - 2000) + " · No. " + dayNumber(d));
    setText("np-edition", ed + " Edition");
    setText("np-edition-ear", ed + " Edition");
  }

  function setText(id, text) { var e = $(id); if (e && e.textContent !== text) e.textContent = text; }
  function edition(h) { return h < 12 ? "Morning" : h < 17 ? "Afternoon" : "Evening"; }
  function dayNumber(d) { return Math.floor((d - new Date(d.getFullYear(), 0, 0)) / 86400000); }
  function roman(n) {
    if (n < 1) return "I";
    var out = "", v = [1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1], r = ["M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"];
    for (var i = 0; i < v.length; i++) while (n >= v[i]) { out += r[i]; n -= v[i]; }
    return out;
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

  var tileN = 0;
  tiles.forEach(function (tile) {
    var color = tile.dataset.color || (tile.dataset.member === "all" ? "#f6ead8" : PALETTE[tileN % PALETTE.length]);
    if (tile.dataset.member !== "all") tileN++;
    tile.style.setProperty("--who", color);
    var ini = tile.querySelector("[data-role=initials]");
    if (ini) ini.textContent = initials(tile.dataset.name);
    var fill = tile.querySelector(".bs-ring-fill");
    fill.setAttribute("stroke-dasharray", RING_C.toFixed(1));
    fill.setAttribute("stroke-dashoffset", RING_C.toFixed(1));
    // The Chore Report: a tap opens that person's list.
    tile.addEventListener("click", function () { openTaskSheet(tile.dataset.member, tile); });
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
    tasksFor.textContent = id === "all" ? "Everyone’s chores" : memberName(id) + "’s chores";
    taskList.textContent = "";
    note(taskNote, "Loading tasks…");
    loadTasks();
  }

  function setRing(tile, done, total, open) {
    var count = tile.querySelector("[data-role=count]");
    var fill = tile.querySelector(".bs-ring-fill");
    if (tile.dataset.member !== "all" && tile.dataset.tasks !== "1") {
      // No Donetick token of their own: nothing to count.
      fill.setAttribute("stroke-dashoffset", RING_C.toFixed(1));
      count.textContent = "—";
      count.setAttribute("aria-label", "no Donetick token yet");
      return;
    }
    var frac = total > 0 ? done / total : (open === 0 ? 1 : 0);
    fill.setAttribute("stroke-dashoffset", (RING_C * (1 - frac)).toFixed(1));
    tile.classList.toggle("is-complete", total > 0 && done >= total);
    if (total > 0) count.textContent = done + " of " + total;
    else count.textContent = open ? "None due" : "All clear";
    count.setAttribute("aria-label", total > 0 ? done + " of " + total + " done today" : count.textContent);
  }

  // ---- The task sheet (opened from the Chore Report) ----------------------
  var taskSheet = $("bs-tasksheet");
  var sheetOpener = null;
  function openTaskSheet(id, from) {
    if (!taskSheet) return;
    sheetOpener = from || null;
    var t = tileFor(id);
    var av = $("bs-tasksheet-avatar");
    av.style.setProperty("--who", t ? t.style.getPropertyValue("--who") : "#f6ead8");
    $("bs-tasksheet-initials").textContent = id === "all" ? "All" : initials(t && t.dataset.name);
    var sub = "tap Done and enter your PIN";
    if (id !== "all" && t && t.dataset.tasks !== "1") sub = "no Donetick token yet";
    $("bs-tasksheet-sub").textContent = sub;
    choose(id);
    taskSheet.hidden = false;
    closePaper();
    $("bs-tasksheet-close").focus();
  }
  function closeTaskSheet() {
    if (!taskSheet || taskSheet.hidden) return;
    taskSheet.hidden = true;
    if (member !== "all") choose("all");
    if (sheetOpener && document.contains(sheetOpener)) sheetOpener.focus();
    sheetOpener = null;
  }
  if (taskSheet) {
    $("bs-tasksheet-close").addEventListener("click", closeTaskSheet);
    taskSheet.addEventListener("click", function (e) { if (e.target === taskSheet) closeTaskSheet(); });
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
      case "no_token":
        renderPeople(data.people);
        note(taskNote, data.message || "This person doesn’t have a Donetick token yet.");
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
      done.addEventListener("click", function () { openPinFor(t, li, done); });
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
  var CHIPS_SHOWN = 1; // in Stop press; the rest are in the timers card
  var CHIP_C = 2 * Math.PI * 14;
  var chips = $("bs-timer-chips");
  var chipEls = {};
  var moreChip = null;
  var timersCard = $("bs-timers");
  var cardChips = $("bs-timers-list");
  var cardChipEls = {};
  var timersOpener = null;
  function openTimersCard(from) {
    if (!timersCard) return;
    timersOpener = from || null;
    timersCard.hidden = false;
    renderTimers();
    $("bs-timers-close").focus();
  }
  function closeTimersCard() {
    if (!timersCard || timersCard.hidden) return;
    timersCard.hidden = true;
    cardChips.textContent = "";
    cardChipEls = {};
    if (timersOpener && document.contains(timersOpener)) timersOpener.focus();
    timersOpener = null;
  }
  if (timersCard) {
    $("bs-timers-close").addEventListener("click", closeTimersCard);
    timersCard.addEventListener("click", function (e) { if (e.target === timersCard) closeTimersCard(); });
    var addMore = $("bs-timers-add");
    if (addMore) addMore.addEventListener("click", function () { closeTimersCard(); openSheet(); });
  }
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

  // Draws the timers as chips in one list, reusing each timer's chip.
  function drawChips(ul, els, list) {
    var keep = {};
    list.forEach(function (tm, i) {
      keep[tm.id] = true;
      var li = els[tm.id] || (els[tm.id] = makeChip(tm.id));
      var isArmed = armed[tm.id] && Date.now() - armed[tm.id] < 4000;
      li.className = "bs-chip" + (tm.done ? " is-done" : "") + (isArmed ? " is-armed" : "");
      li.querySelector(".bs-chip-label").textContent = tm.label;
      var time = tm.done ? "Done!" : fmt(tm.left);
      if (isArmed) time = tm.id.indexOf("lva:") === 0 ? "Ask the assistant" : "Cancel?";
      li.querySelector(".bs-chip-time").textContent = time;
      var frac = tm.done ? 0 : Math.max(0, Math.min(1, tm.left / (tm.total || 1)));
      li.querySelector(".bs-chip-fill").setAttribute("stroke-dashoffset", (CHIP_C * (1 - frac)).toFixed(1));
      li.querySelector("button").setAttribute("aria-label", tm.label + ": " + (tm.done ? "done, tap to stop" : fmt(tm.left) + " left" +
        (tm.id.indexOf("lva:") === 0 ? "" : ", tap twice to cancel")));
      if (ul.children[i] !== li) ul.insertBefore(li, ul.children[i] || null);
    });
    Object.keys(els).forEach(function (id) {
      if (!keep[id]) { els[id].remove(); delete els[id]; }
    });
  }

  function renderTimers() {
    var list = allTimers();
    var ringingNow = [];
    list.forEach(function (tm) {
      if (tm.done) {
        if (tm.id.indexOf("lva:") !== 0 && !rang[tm.id]) { rang[tm.id] = true; chime(); }
        ringingNow.push(tm);
      }
    });
    Object.keys(armed).forEach(function (id) {
      if (!list.some(function (tm) { return tm.id === id; })) delete armed[id];
    });
    // Stop press shows the first timer; with two or more, "+N more" opens
    // the timers card with all of them.
    drawChips(chips, chipEls, list.slice(0, CHIPS_SHOWN));
    var hiddenCount = list.length - CHIPS_SHOWN;
    if (hiddenCount > 0) {
      if (!moreChip) {
        moreChip = el("li", "bs-chip bs-chip-more");
        var mb = el("button", "bs-chip-btn");
        mb.type = "button";
        mb.setAttribute("aria-haspopup", "dialog");
        mb.addEventListener("click", function () { openTimersCard(mb); });
        moreChip.append(mb);
      }
      moreChip.firstChild.textContent = "+" + hiddenCount + " more";
      moreChip.firstChild.setAttribute("aria-label", "See all " + list.length + " timers");
      chips.append(moreChip);
    } else if (moreChip) {
      moreChip.remove();
    }
    if (timersCard && !timersCard.hidden) {
      if (list.length <= CHIPS_SHOWN) closeTimersCard(); // the last one is in Stop press
      else {
        drawChips(cardChips, cardChipEls, list);
        $("bs-timers-sub").textContent = plural(list.length, "timer") + " running";
      }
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
      bits.push(d.toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" }));
    }
    if (m.years_ago) bits.push(m.years_ago === 1 ? "a year ago" : m.years_ago + " years ago");
    if (m.place) bits.push(m.place);
    return bits.join(" · ");
  }
  var NUMBER_WORDS = ["Zero", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve"];
  function photoHeadline(m) {
    if (!m || !m.years_ago) return m ? "Picture of the Day" : "One Year Ago Today";
    var n = m.years_ago;
    return (NUMBER_WORDS[n] || String(n)) + (n === 1 ? " Year" : " Years") + " Ago Today";
  }

  function loadPhoto() {
    if (!photoOn) return;
    fetch("/api/big-screen/photo", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (m) {
        if (!m) return;
        photoMeta = m.status === "ok" ? m : null;
        setText("np-lead-head", photoHeadline(photoMeta));
        var img = $("bs-photo-img"), noteEl = $("bs-photo-note");
        if (!img) return;
        if (photoMeta) {
          if (img.getAttribute("src") !== m.url) img.src = m.url;
          img.alt = (m.years_ago ? "A picture from " + photoCaption(m) : "Today’s picture" + (m.place ? ", " + m.place : ""));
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

  if ($("bs-paper-open")) $("bs-paper-open").addEventListener("click", function (e) { e.stopPropagation(); openPaper(); });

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

  function overlaysClosed() {
    return [pinModal, calView, addEl, taskSheet, timersCard, recipeSheet, $("bs-housemap")].every(function (o) { return !o || o.hidden; });
  }

  function idleCheck() {
    var idle = Date.now() - lastTouch;
    if (member !== "all" && idle > PERSON_IDLE) choose("all");
    if (idle > PERSON_IDLE && !live) {
      closeNote(); closeSheet(); closePinModal(); closeAdd(); closeCal(); closeTaskSheet(); closeTimersCard(); closeRecipe();
      // The Home Map (big-screen-map.js) closes itself on this.
      document.dispatchEvent(new CustomEvent("bs:idle"));
    }
    if (paperMinutes > 0 && idle > paperMinutes * 60000 && paper.hidden && announce.hidden &&
        ringing.hidden && voice === "idle" && !document.hidden &&
        (!noteBoard || noteBoard.hidden) && (!tsheet || tsheet.hidden) && overlaysClosed()) {
      openPaper();
    }
  }

  // ---- The family and their PINs ---------------------------------------------
  // Each person's tile carries whether they have a PIN and a Donetick token
  // (never the token or PIN themselves). Their PIN ticks chores off as them
  // and puts their name on events they add.
  var people = tiles.filter(function (t) { return t.dataset.member !== "all"; }).map(function (t) {
    return {
      id: t.dataset.member, name: t.dataset.name, color: t.style.getPropertyValue("--who") || PALETTE[0],
      pin: t.dataset.pin === "1", tasks: t.dataset.tasks === "1"
    };
  });
  function person(id) {
    for (var i = 0; i < people.length; i++) if (people[i].id === id) return people[i];
    return null;
  }
  function badge(p) {
    var b = el("span", "bs-badge", initials(p.name));
    b.style.setProperty("--who", p.color);
    b.title = p.name;
    return b;
  }
  function familyBadge() {
    var b = el("span", "bs-badge is-family");
    b.title = "The family";
    b.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 11l9-8 9 8v10h-6v-6H9v6H3z"/></svg>'; // fixed markup
    return b;
  }
  function badges(ids, wrap) {
    var list = (ids || []).map(person).filter(Boolean);
    if (!list.length) wrap.append(familyBadge());
    list.slice(0, 4).forEach(function (p) { wrap.append(badge(p)); });
    if (list.length > 4) wrap.append(el("span", "bs-badge is-more", "+" + (list.length - 4)));
    return wrap;
  }

  // A 4-digit PIN pad: four pips, 0–9, Clear and Back. onPin gets the PIN
  // as soon as the fourth digit is in; the caller then says how it went.
  function makePinPad(onPin) {
    var root = el("div", "bs-pinpad");
    var title = el("h3", "bs-pin-title", "Your PIN");
    var pips = el("div", "bs-pips");
    pips.setAttribute("aria-hidden", "true");
    for (var i = 0; i < 4; i++) pips.append(el("span", "bs-pip"));
    var shown = el("p", "visually-hidden");
    shown.setAttribute("aria-live", "polite");
    var keys = el("div", "bs-pin-keys");
    ["1", "2", "3", "4", "5", "6", "7", "8", "9", "clear", "0", "back"].forEach(function (k) {
      var b = el("button", "bs-pin-key" + (k.length > 1 ? " is-word" : ""));
      b.type = "button";
      b.dataset.key = k;
      if (k === "clear") b.textContent = "Clear";
      else if (k === "back") { b.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 5h11v14H9l-6-7z M12 9l6 6M18 9l-6 6"/></svg>'; b.append(" Back"); b.setAttribute("aria-label", "Back"); }
      else b.textContent = k;
      keys.append(b);
    });
    var msg = el("p", "bs-pin-msg");
    msg.setAttribute("role", "status");
    var foot = el("p", "bs-pin-foot", "After 3 wrong PINs the pad rests for 10 seconds.");
    root.append(title, pips, shown, keys, msg, foot);
    var digits = "", busy = false, off = false, lockUntil = 0, lockTimer = null;
    function draw() {
      Array.prototype.forEach.call(pips.children, function (p, i) { p.classList.toggle("is-on", i < digits.length); });
      shown.textContent = digits.length ? plural(digits.length, "digit") + " typed" : "";
      var locked = Date.now() < lockUntil;
      root.classList.toggle("is-locked", locked);
      Array.prototype.forEach.call(keys.children, function (b) { b.disabled = busy || locked || off; });
    }
    keys.addEventListener("click", function (e) {
      var b = e.target.closest("[data-key]");
      if (!b || b.disabled) return;
      var k = b.dataset.key;
      if (k === "clear") digits = "";
      else if (k === "back") digits = digits.slice(0, -1);
      else if (digits.length < 4) digits += k;
      msg.textContent = "";
      msg.classList.remove("is-error");
      draw();
      if (digits.length === 4) { busy = true; draw(); onPin(digits); }
    });
    var api = {
      el: root,
      setName: function (name) { title.textContent = name ? name + ", your PIN" : "Your PIN"; },
      reset: function () { digits = ""; busy = false; msg.textContent = ""; msg.classList.remove("is-error"); draw(); },
      enable: function (on, why) { off = !on; if (why != null) { msg.textContent = why; msg.classList.remove("is-error"); } draw(); },
      say: function (text, bad) { digits = ""; busy = false; msg.textContent = text || ""; msg.classList.toggle("is-error", !!bad); draw(); },
      wrong: function (left) {
        root.classList.remove("is-shake");
        void root.offsetWidth; // restart the shake
        root.classList.add("is-shake");
        api.say("That PIN isn’t right · " + plural(left, "try", "tries") + " left", true);
      },
      lock: function (secs) {
        lockUntil = Date.now() + secs * 1000;
        digits = ""; busy = false;
        clearInterval(lockTimer);
        var tick = function () {
          var left = Math.ceil((lockUntil - Date.now()) / 1000);
          if (left <= 0) {
            clearInterval(lockTimer);
            msg.textContent = "Try again now.";
            msg.classList.remove("is-error");
          } else {
            msg.textContent = "Too many wrong PINs. Try again in " + left + "s";
            msg.classList.add("is-error");
          }
          draw();
        };
        tick();
        lockTimer = setInterval(tick, 250);
      }
    };
    draw();
    return api;
  }

  // What a PIN-gated request answered: true when it went through.
  function pinAnswer(pad, r, data) {
    if (r.ok) return true;
    if (data.code === "wrong_pin") pad.wrong(data.attempts_left || 0);
    else if (data.code === "locked") pad.lock(data.retry_in || 10);
    else pad.say(data.error || "That didn’t work. Try again.", true);
    return false;
  }

  function postJSON(url, body) {
    return fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (d) { return { r: r, data: d }; }); });
  }

  // ---- Ticking a chore off: who did it, and their PIN ---------------------------
  var pinModal = $("bs-pinmodal");
  var pinTask = null, pinWho = null;
  var taskPad = null;
  function pickWho(id) {
    pinWho = id;
    var p = person(id);
    $("bs-pm-who").querySelectorAll("[data-who]").forEach(function (b) { b.setAttribute("aria-pressed", String(b.dataset.who === id)); });
    taskPad.setName(p ? p.name : "");
    taskPad.reset();
    if (!p) taskPad.enable(false, "Tap who did it first.");
    else if (!p.pin) taskPad.enable(false, p.name + " doesn’t have a PIN yet. Set one in Admin → Big Screen.");
    else taskPad.enable(true, "");
  }
  function openPinFor(t, li, btn) {
    if (!pinModal) return;
    pinTask = { t: t, li: li, btn: btn };
    $("bs-pm-task").textContent = t.name;
    var can = (t.members || []).map(person).filter(Boolean);
    var grid = $("bs-pm-who");
    grid.textContent = "";
    can.forEach(function (p) {
      var b = el("button", "bs-who-tile" + (p.pin ? "" : " is-nopin"));
      b.type = "button";
      b.dataset.who = p.id;
      b.setAttribute("aria-pressed", "false");
      b.append(badge(p), el("span", "bs-who-name", p.name));
      if (!p.pin) b.append(el("small", "", "no PIN yet"));
      b.addEventListener("click", function () { pickWho(p.id); });
      grid.append(b);
    });
    $("bs-pm-none").hidden = can.length > 0;
    var first = null;
    if (member !== "all" && person(member) && (t.members || []).indexOf(member) >= 0) first = member;
    else if (t.who_id && (t.members || []).indexOf(t.who_id) >= 0) first = t.who_id;
    else if (can.length === 1) first = can[0].id;
    pickWho(first);
    if (!can.length) taskPad.enable(false, "");
    pinModal.hidden = false;
    closePaper();
    $("bs-pm-cancel").focus();
  }
  function closePinModal() {
    if (!pinModal || pinModal.hidden) return;
    pinModal.hidden = true;
    if (taskPad) taskPad.reset();
    pinTask = null;
  }
  if (pinModal) {
    taskPad = makePinPad(function (pin) {
      var job = pinTask;
      if (!job || !pinWho) return;
      postJSON("/api/big-screen/tasks/complete", { member_id: pinWho, chore_id: job.t.id, pin: pin }).then(function (res) {
        if (!pinAnswer(taskPad, res.r, res.data)) return;
        closePinModal();
        job.li.classList.add("is-done");
        job.btn.disabled = true;
        note(taskNote, "Ticked off for " + (person(res.data.member) || { name: "you" }).name + ". Nice!");
        setTimeout(loadTasks, 350);
      }).catch(function () { taskPad.say("Can’t reach the dashboard. Try again.", true); });
    });
    $("bs-pm-pad").append(taskPad.el);
    $("bs-pm-cancel").addEventListener("click", closePinModal);
    pinModal.addEventListener("click", function (e) { if (e.target === pinModal) closePinModal(); });
  }

  // ---- Calendar: dates and events ----------------------------------------------
  var calOn = body.dataset.calendar === "1";
  var calCard = $("bs-cal-list");
  var calNote = $("bs-cal-note");
  function ymd(d) {
    return d.getFullYear() + "-" + String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0");
  }
  function midnight(d) { return new Date(d.getFullYear(), d.getMonth(), d.getDate()); }
  function addDays(d, n) { return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n); }
  function sameDay(a, b) { return ymd(a) === ymd(b); }
  function timeText(d) {
    return d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" }).replace(":00 ", " ").replace(/^0/, "");
  }
  function dayWord(d, long) {
    var today = midnight(new Date(now()));
    if (sameDay(d, today)) return "Today";
    if (sameDay(d, addDays(today, 1))) return "Tomorrow";
    return d.toLocaleDateString(undefined, long ? { weekday: "long", day: "numeric", month: "long" } : { weekday: "short", day: "numeric", month: "short" });
  }
  // The events touching the day d.
  function eventsOn(evs, d) {
    var k = ymd(d), from = midnight(d).getTime(), to = addDays(d, 1).getTime();
    return evs.filter(function (e) {
      if (e.all_day) return e.start_date <= k && k < e.end_date;
      var s = Date.parse(e.start), en = Date.parse(e.end);
      if (en <= s) en = s + 60000;
      return s < to && en > from;
    });
  }
  function whenText(e, d) {
    if (e.all_day) return "All day";
    var s = new Date(e.start), en = new Date(e.end);
    if (d && !sameDay(s, d)) return en > addDays(d, 1) ? "All day" : "Until " + timeText(en);
    return timeText(s) + (en > s ? " – " + timeText(en) : "");
  }
  function fetchCal(from, to) {
    return fetch("/api/big-screen/calendar?start=" + ymd(from) + "&end=" + ymd(to), { cache: "no-store" }).then(function (r) {
      if (r.status === 403) { window.location.reload(); return null; }
      if (!r.ok) throw new Error("calendar " + r.status);
      return r.json();
    });
  }
  function eventRow(e, d, cls) {
    var li = el("li", "bs-ev" + (cls ? " " + cls : "") + (e.all_day ? " is-allday" : ""));
    var who = e.who || [];
    if (who.length === 1 && person(who[0])) li.style.setProperty("--who", person(who[0]).color);
    li.append(el("span", "bs-ev-time", whenText(e, d)));
    li.append(el("span", "bs-ev-title", e.title));
    li.append(badges(who, el("span", "bs-ev-who")));
    return li;
  }

  // The Day Ahead: what's left today (the next one marked), or the next
  // day with anything on when today is done.
  var DAY_MAX = 4;
  function countWord(n) { return n <= 12 ? NUMBER_WORDS[n] : String(n); }
  function loadCalCard() {
    if (!calOn || !calCard) return;
    var today = midnight(new Date(now()));
    fetchCal(today, addDays(today, 8)).then(function (data) {
      if (!data) return;
      calCard.textContent = "";
      var evs = data.events || [];
      var t = now();
      var left = eventsOn(evs, today).filter(function (e) { return e.all_day || Date.parse(e.end) > t; });
      var day = today, heading;
      if (left.length) {
        heading = left.length === 1 ? "One More Thing Today" : countWord(left.length) + " More Things Today";
      } else {
        for (var i = 1; i < 8; i++) {
          var on = eventsOn(evs, addDays(today, i));
          if (on.length) { day = addDays(today, i); left = on; break; }
        }
        heading = left.length ? "Nothing More Today · " + dayWord(day) : "A Quiet Day Ahead";
      }
      setText("np-day-headline", heading);
      // The next: the first timed event that hasn't ended (today), else
      // the first of the day shown.
      var next = null;
      left.forEach(function (e) { if (!next && !e.all_day) next = e; });
      if (!next) next = left[0] || null;
      left.slice(0, DAY_MAX).forEach(function (e) {
        var li = eventRow(e, day, "np-ev" + (e === next ? " is-next" : ""));
        if (e === next) li.prepend(el("span", "np-next-tag", Date.parse(e.start) <= t && !e.all_day ? "Now" : "Next"));
        calCard.append(li);
      });
      var msg = "";
      if (left.length > DAY_MAX) msg = "And " + plural(left.length - DAY_MAX, "more") + " — tap The Day Ahead.";
      if (!evs.length && data.status === "unconfigured") msg = "Nothing yet. Add an event, or connect BeaconCal in Admin → Big Screen.";
      if (data.status === "error") msg = (msg ? msg + " " : "") + "BeaconCal isn’t answering, so only events added here show." + (data.error ? " (" + data.error + ")" : "");
      note(calNote, msg, data.status === "error");
    }).catch(function () { note(calNote, "Can’t reach the dashboard. Trying again shortly.", true); });
  }

  // ---- The front page's words: weather, supper, countdown ---------------------------
  var loadingFront = false;
  function loadFront() {
    if (loadingFront) return;
    loadingFront = true;
    fetch("/api/big-screen/front", { cache: "no-store", headers: { Accept: "application/json" } })
      .then(function (r) {
        if (r.status === 404 || r.status === 403) { window.location.reload(); return null; }
        return r.ok ? r.json() : null;
      })
      .then(function (f) { if (f) renderFront(f); })
      .catch(function () { /* tried again later */ })
      .finally(function () { loadingFront = false; });
  }
  function renderFront(f) {
    setText("np-title", f.masthead || "");
    var w = f.weather || {};
    var wx = $("np-weather");
    if (wx) wx.dataset.status = w.status || "unconfigured";
    if (w.status === "ok") {
      setText("np-wx-temp", w.temp + "°");
      setText("np-wx-cond", w.condition || "");
      setText("np-wx-range", "High " + w.high + "° · Low " + w.low + "°");
    } else {
      setText("np-wx-temp", "—");
      setText("np-wx-cond", "");
      setText("np-wx-range", w.status === "error" ? "The forecast isn’t answering." + (w.error ? " (" + w.error + ")" : "") :
        body.dataset.signedIn === "1" ? "Set a place in Admin → Big Screen → Front Page." : "No forecast yet.");
    }
    setText("np-wx-place", w.location || "");

    var sup = f.supper || {};
    var supEl = $("np-supper");
    if (supEl) {
      var recipes = (sup.recipes || []).filter(function (r) { return r && ((r.ingredients || []).length || (r.steps || []).length); });
      supEl.textContent = "";
      supEl.classList.toggle("is-empty", !sup.planned);
      supEl.classList.toggle("has-recipe", recipes.length > 0);
      if (recipes.length) {
        // The meal's name opens its recipe.
        var link = el("button", "np-supper-link");
        link.type = "button";
        link.setAttribute("aria-haspopup", "dialog");
        link.setAttribute("aria-label", (sup.text || "Tonight’s supper") + ": open the recipe");
        link.append(el("span", "np-supper-name", sup.text || ""), el("span", "np-supper-cue", recipes.length > 1 ? recipes.length + " recipes ›" : "Recipe ›"));
        link.addEventListener("click", function () { openRecipe(recipes, 0, link); });
        supEl.append(link);
      } else {
        supEl.textContent = sup.text || "No supper planned yet";
      }
      if (recipeSheet && !recipeSheet.hidden && !recipes.length) closeRecipe();
    }
    setText("np-supper-note", { override: "Tonight’s special", tandoor: "From Tandoor’s meal plan", weekly: "From the week’s menu" }[sup.source || (sup.override ? "override" : sup.planned ? "weekly" : "")] || "");

    var c = f.countdown;
    var bigEl = $("np-count-days");
    if (bigEl) {
      var box = bigEl.closest(".np-story");
      box.classList.toggle("is-today", !!c && c.days === 0);
      box.classList.toggle("is-empty", !c);
      if (!c) {
        setText("np-count-days", "—"); setText("np-count-unit", "");
        setText("np-count-what", "Nothing to count down to yet.");
      } else if (c.days === 0) {
        setText("np-count-days", "Today!"); setText("np-count-unit", "");
        setText("np-count-what", c.title);
      } else {
        setText("np-count-days", String(c.days)); setText("np-count-unit", c.days === 1 ? "day until" : "days until");
        setText("np-count-what", c.title);
      }
    }
  }

  // ---- Tonight's recipe (from Tandoor): name, ingredients on top, then steps ---------
  var recipeSheet = $("np-recipe");
  var recipeOpener = null;
  var recipeList = [];
  function minutes(n) {
    if (!n) return "";
    var h = Math.floor(n / 60), m = n % 60;
    return h ? h + " h" + (m ? " " + m + " min" : "") : m + " min";
  }
  function showRecipe(i) {
    var r = recipeList[i];
    if (!r) return;
    $("np-recipe-title").textContent = r.name || "Tonight’s recipe";
    var meta = [];
    if (r.servings_text || r.servings) meta.push("Serves " + (r.servings ? String(r.servings) : "") + (r.servings_text ? (r.servings ? " " : "") + r.servings_text : ""));
    if (r.working_time) meta.push("Prep " + minutes(r.working_time));
    if (r.waiting_time) meta.push("Cook & wait " + minutes(r.waiting_time));
    $("np-recipe-meta").textContent = meta.join(" · ");
    $("np-recipe-tabs").querySelectorAll("[role=tab]").forEach(function (t, j) {
      t.setAttribute("aria-selected", j === i ? "true" : "false");
      t.tabIndex = j === i ? 0 : -1;
    });

    var ings = $("np-recipe-ings");
    ings.textContent = "";
    (r.ingredients || []).forEach(function (it) {
      var li = el("li", it.header ? "np-ing-head" : "np-ing");
      if (it.header) {
        li.textContent = it.food || "";
      } else {
        var btn = el("button", "np-ing-btn");
        btn.type = "button";
        btn.setAttribute("aria-pressed", "false");
        btn.append(el("span", "np-ing-box"));
        var qty = [it.amount, it.unit].filter(Boolean).join(" ");
        if (qty) btn.append(el("b", "np-ing-qty", qty));
        btn.append(el("span", "np-ing-food", it.food || ""));
        if (it.note) btn.append(el("span", "np-ing-note", it.note));
        btn.addEventListener("click", function () {
          var on = btn.getAttribute("aria-pressed") !== "true";
          btn.setAttribute("aria-pressed", on ? "true" : "false");
        });
        li.append(btn);
      }
      ings.append(li);
    });
    if (!ings.children.length) ings.append(el("li", "np-recipe-none", "No ingredients listed in Tandoor."));

    var steps = $("np-recipe-steps");
    steps.textContent = "";
    (r.steps || []).forEach(function (st) {
      var li = el("li", "np-step");
      if (st.name || st.minutes) {
        var head = el("p", "np-step-head");
        if (st.name) head.append(el("b", null, st.name));
        if (st.minutes) head.append(el("span", "np-step-time", minutes(st.minutes)));
        li.append(head);
      }
      if (st.text) li.append(el("p", "np-step-text", st.text));
      steps.append(li);
    });
    if (!steps.children.length) steps.append(el("li", "np-recipe-none", "No steps written in Tandoor."));
    $("np-recipe-body").scrollTop = 0;
  }
  function openRecipe(list, i, from) {
    if (!recipeSheet || !list.length) return;
    recipeList = list;
    recipeOpener = from || null;
    var tabs = $("np-recipe-tabs");
    tabs.textContent = "";
    tabs.hidden = list.length < 2;
    if (list.length > 1) {
      list.forEach(function (r, j) {
        var t = el("button", "np-recipe-tab", r.name || "Recipe " + (j + 1));
        t.type = "button";
        t.setAttribute("role", "tab");
        t.setAttribute("aria-controls", "np-recipe-body");
        t.addEventListener("click", function () { showRecipe(j); });
        t.addEventListener("keydown", function (e) {
          if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
          var k = (j + (e.key === "ArrowRight" ? 1 : list.length - 1)) % list.length;
          showRecipe(k);
          tabs.children[k].focus();
        });
        tabs.append(t);
      });
    }
    showRecipe(i || 0);
    recipeSheet.hidden = false;
    closePaper();
    $("np-recipe-close").focus();
  }
  function closeRecipe() {
    if (!recipeSheet || recipeSheet.hidden) return;
    recipeSheet.hidden = true;
    if (recipeOpener && document.contains(recipeOpener)) recipeOpener.focus();
    recipeOpener = null;
  }
  if (recipeSheet) {
    $("np-recipe-close").addEventListener("click", closeRecipe);
    recipeSheet.addEventListener("click", function (e) { if (e.target === recipeSheet) closeRecipe(); });
  }

  // ---- Calendar: the full view (Today / Week / Month) ---------------------------------
  var calView = $("bs-calview");
  var cv = { view: "month", date: midnight(new Date()), seq: 0 };
  var WEEKDAYS = [0, 1, 2, 3, 4, 5, 6].map(function (i) { return new Date(2023, 0, 1 + i).toLocaleDateString(undefined, { weekday: "short" }); });
  function cvRange() {
    var d = cv.date;
    if (cv.view === "day") return [d, addDays(d, 1)];
    if (cv.view === "week") { var s = addDays(d, -d.getDay()); return [s, addDays(s, 7)]; }
    var first = new Date(d.getFullYear(), d.getMonth(), 1);
    var start = addDays(first, -first.getDay());
    return [start, addDays(start, 42)];
  }
  function cvLabel() {
    var d = cv.date;
    if (cv.view === "day") return dayWord(d, true);
    if (cv.view === "week") {
      var r = cvRange(), last = addDays(r[1], -1);
      return r[0].toLocaleDateString(undefined, { day: "numeric", month: "short" }) + " – " + last.toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
    }
    return d.toLocaleDateString(undefined, { month: "long", year: "numeric" });
  }
  function renderCal(evs) {
    var bodyEl = $("bs-cv-body");
    bodyEl.textContent = "";
    bodyEl.dataset.view = cv.view;
    var today = midnight(new Date(now()));
    var r = cvRange();
    if (cv.view === "day") {
      var on = eventsOn(evs, cv.date);
      var list = el("ul", "bs-ev-list bs-day-list");
      on.forEach(function (e) {
        var li = eventRow(e, cv.date, "is-big");
        if (e.added_by && person(e.added_by)) li.append(el("span", "bs-ev-by", "Added by " + person(e.added_by).name));
        list.append(li);
      });
      if (!on.length) bodyEl.append(el("p", "bs-cv-empty", "Nothing on the calendar " + (sameDay(cv.date, today) ? "today" : "that day") + "."));
      bodyEl.append(list);
      var add = el("button", "bs-btn is-accent bs-cv-addday", "+ Add an event " + (sameDay(cv.date, today) ? "today" : "on " + dayWord(cv.date)));
      add.type = "button";
      add.addEventListener("click", function () { openAdd(cv.date); });
      bodyEl.append(add);
      return;
    }
    var head = el("div", "bs-cv-weekdays");
    WEEKDAYS.forEach(function (w, i) {
      var h = el("span", "", w);
      if (cv.view === "month" && i === today.getDay()) h.className = "is-today";
      head.append(h);
    });
    var grid = el("div", "bs-cv-grid");
    var days = Math.round((r[1] - r[0]) / 86400000);
    var quiet = true;
    for (var i = 0; i < days; i++) {
      var d = addDays(r[0], i);
      var cell = el("button", "bs-cv-cell");
      cell.type = "button";
      if (sameDay(d, today)) cell.classList.add("is-today");
      if (d < today) cell.classList.add("is-past");
      if (cv.view === "month" && d.getMonth() !== cv.date.getMonth()) cell.classList.add("is-other");
      var num = el("span", "bs-cv-num", cv.view === "week" ? d.toLocaleDateString(undefined, { weekday: "short", day: "numeric" }) : String(d.getDate()));
      if (cv.view === "month" && (d.getDate() === 1 || i === 0) && d.getMonth() !== cv.date.getMonth()) num.append(el("small", "", " " + d.toLocaleDateString(undefined, { month: "short" })));
      if (sameDay(d, today)) num.append(el("b", "bs-cv-todaytag", " Today"));
      cell.append(num);
      var on = eventsOn(evs, d);
      if (on.length) quiet = false;
      var max = cv.view === "week" ? 8 : 3;
      var list = el("ul", "bs-ev-list");
      on.slice(0, on.length > max ? max - 1 : max).forEach(function (e) { list.append(eventRow(e, d, "is-small")); });
      cell.append(list);
      if (on.length > max) cell.append(el("span", "bs-cv-more", "+" + (on.length - max + 1) + " more"));
      cell.setAttribute("aria-label", dayWord(d, true) + ": " + (on.length ? plural(on.length, "event") : "nothing on"));
      (function (day) { cell.addEventListener("click", function () { cv.view = "day"; cv.date = day; showCal(); }); })(d);
      grid.append(cell);
    }
    bodyEl.append(head, grid);
    if (quiet) bodyEl.append(el("p", "bs-cv-quiet", cv.view === "week" ? "A quiet week: nothing on the calendar" : "A quiet month: nothing on the calendar"));
  }
  function showCal() {
    if (!calView) return;
    $("bs-cv-label").textContent = cvLabel();
    calView.querySelectorAll("[data-view]").forEach(function (b) {
      var on = b.dataset.view === cv.view && (cv.view !== "day" || sameDay(cv.date, midnight(new Date(now()))));
      b.setAttribute("aria-pressed", String(on || (b.dataset.view === "today" && cv.view === "day" && sameDay(cv.date, midnight(new Date(now()))))));
    });
    var seq = ++cv.seq;
    var r = cvRange();
    note($("bs-cv-status"), "Loading…");
    fetchCal(r[0], r[1]).then(function (data) {
      if (!data || seq !== cv.seq) return;
      renderCal(data.events || []);
      note($("bs-cv-status"), data.status === "error" ? "BeaconCal isn’t answering: only events added here show." + (data.error ? " (" + data.error + ")" : "") :
        data.status === "unconfigured" ? "BeaconCal isn’t connected: these are the events added here." : "", data.status === "error");
    }).catch(function () { if (seq === cv.seq) note($("bs-cv-status"), "Can’t reach the dashboard. Try again.", true); });
  }
  function openCal() {
    if (!calView) return;
    calView.hidden = false;
    closePaper();
    showCal();
    $("bs-cv-close").focus();
  }
  function closeCal() { if (calView) calView.hidden = true; }
  if (calView) {
    $("bs-cv-close").addEventListener("click", closeCal);
    $("bs-cv-add").addEventListener("click", function () { openAdd(cv.view === "day" ? cv.date : null); });
    $("bs-cv-prev").addEventListener("click", function () { step(-1); });
    $("bs-cv-next").addEventListener("click", function () { step(1); });
    calView.querySelectorAll("[data-view]").forEach(function (b) {
      b.addEventListener("click", function () {
        if (b.dataset.view === "today") { cv.view = "day"; cv.date = midnight(new Date(now())); }
        else cv.view = b.dataset.view;
        showCal();
      });
    });
  }
  function step(n) {
    var d = cv.date;
    if (cv.view === "day") cv.date = addDays(d, n);
    else if (cv.view === "week") cv.date = addDays(d, 7 * n);
    else cv.date = new Date(d.getFullYear(), d.getMonth() + n, 1);
    showCal();
  }
  if ($("bs-cal-open")) $("bs-cal-open").addEventListener("click", function () { cv.view = "month"; cv.date = midnight(new Date(now())); openCal(); });
  if ($("bs-cal-add")) $("bs-cal-add").addEventListener("click", function () { openAdd(null); });
  if (calCard) calCard.addEventListener("click", function () { cv.view = "week"; cv.date = midnight(new Date(now())); openCal(); });

  // ---- Add an event: who (and their PIN), what, which day, what time ----------------------
  var addEl = $("bs-add");
  var ev = null; // the event being made
  var addPad = null;
  var undoTimer = null;
  var STEP_NAMES = ["Who", "What", "Day", "Time"];
  var LENGTHS_MIN = [[30, "30 min"], [60, "1 hour"], [90, "1½ hours"], [120, "2 hours"], [180, "3 hours"]];
  function freshEvent(keepWho) {
    return {
      step: keepWho && ev && ev.pin ? 2 : 1, who: keepWho && ev ? ev.who : null, pin: keepWho && ev ? ev.pin : "",
      title: "", attendees: [], date: null, hour: 0, minute: 0, pm: true, allDay: false, minutes: 60, dayOffset: 0, shift: true
    };
  }
  function eventTimes() {
    var h = ev.hour % 12 + (ev.pm ? 12 : 0);
    var s = new Date(ev.date.getFullYear(), ev.date.getMonth(), ev.date.getDate(), h, ev.minute);
    return [s, new Date(s.getTime() + ev.minutes * 60000)];
  }
  function lengthWord(min) {
    for (var i = 0; i < LENGTHS_MIN.length; i++) if (LENGTHS_MIN[i][0] === min) return LENGTHS_MIN[i][1];
    return min + " min";
  }
  function whenLine() {
    if (!ev.date) return null;
    var day = ev.date.toLocaleDateString(undefined, { weekday: "long", day: "numeric", month: "long" });
    if (ev.allDay) return day + " · all day";
    if (!ev.hour) return day;
    var t = eventTimes();
    return day + " · " + timeText(t[0]) + " – " + timeText(t[1]);
  }
  function drawHead() {
    var stepNo = ev.step === "done" ? 4 : ev.step;
    $("bs-add-step").textContent = ev.step === "done" ? "The new event · added" : "The new event · step " + stepNo + " of 4, " + STEP_NAMES[stepNo - 1].toLowerCase();
    var t = $("bs-add-title");
    t.textContent = ev.title || "What is it?";
    t.classList.toggle("is-pending", !ev.title);
    if (!ev.title) t.append(el("span", "bs-add-notyet", " · not yet"));
    var w = $("bs-add-when");
    var line = whenLine();
    w.textContent = line || "Which day and what time?";
    w.classList.toggle("is-pending", !line);
    if (!line) w.append(el("span", "bs-add-notyet", " · not yet"));
    var who = $("bs-add-badges");
    who.textContent = "";
    badges(ev.attendees, who);
    $("bs-add-by").textContent = ev.who && person(ev.who) ? person(ev.who).name : "—";
    var crumbs = $("bs-add-crumbs");
    crumbs.textContent = "";
    STEP_NAMES.forEach(function (n, i) {
      var li = el("li", "");
      var state = ev.step === "done" || i + 1 < stepNo ? "done" : i + 1 === stepNo ? "now" : "next";
      li.className = "is-" + state;
      li.append(el("b", "", n), " " + state);
      if (state === "now") li.setAttribute("aria-current", "step");
      crumbs.append(li);
    });
    var back = $("bs-add-back"), next = $("bs-add-next");
    back.hidden = ev.step === 1 || ev.step === "done" || (ev.step === 2 && false);
    next.hidden = ev.step === 1 || ev.step === "done";
    next.textContent = ev.step === 4 ? "Save" : "Next";
    next.classList.toggle("is-save", ev.step === 4);
    next.disabled = (ev.step === 2 && !ev.title.trim()) || (ev.step === 3 && !ev.date) || (ev.step === 4 && !ev.allDay && !ev.hour);
    $("bs-add-cancel").hidden = ev.step === "done";
  }
  function showStep(n) {
    ev.step = n;
    addEl.querySelectorAll("[data-step]").forEach(function (s) { s.hidden = String(s.dataset.step) !== String(n); });
    $("bs-add-error").textContent = "";
    if (n === 1) drawWho();
    if (n === 2) drawWhat();
    if (n === 3) drawDays();
    if (n === 4) drawTime();
    drawHead();
  }
  function openAdd(day) {
    if (!addEl) return;
    clearInterval(undoTimer);
    ev = freshEvent(false);
    if (day) ev.date = midnight(day);
    addEl.hidden = false;
    closePaper();
    showStep(1);
  }
  function closeAdd() {
    if (!addEl || addEl.hidden) return;
    addEl.hidden = true;
    clearInterval(undoTimer);
    ev = null; // forget the PIN
    if (addPad) addPad.reset();
  }

  // Step 1: who's adding it, and their PIN.
  function drawWho() {
    var grid = $("bs-add-people");
    grid.textContent = "";
    people.forEach(function (p) {
      var b = el("button", "bs-who-tile" + (p.pin ? "" : " is-nopin"));
      b.type = "button";
      b.dataset.who = p.id;
      b.setAttribute("aria-pressed", String(ev.who === p.id));
      b.append(badge(p), el("span", "bs-who-name", p.name));
      if (!p.pin) b.append(el("small", "", "no PIN yet"));
      b.addEventListener("click", function () { ev.who = p.id; ev.pin = ""; drawWho(); drawHead(); });
      grid.append(b);
    });
    if (!people.length) grid.append(el("p", "bs-note", "Add the family in Admin → Big Screen → General & Roster first."));
    var p = person(ev.who);
    addPad.setName(p ? p.name : "");
    addPad.reset();
    if (!p) addPad.enable(false, "Tap your name first.");
    else if (!p.pin) addPad.enable(false, p.name + " needs a PIN first: set one in Admin → Big Screen.");
    else addPad.enable(true, "");
  }

  // Step 2: what it is (an on-screen keyboard) and who it's for.
  var KB_ROWS = ["1234567890", "QWERTYUIOP", "ASDFGHJKL'", "ZXCVBNM,.?"];
  function typeKey(k) {
    if (k === "back") ev.title = ev.title.slice(0, -1);
    else if (k === "clear") ev.title = "";
    else if (k === "shift") { ev.shift = !ev.shift; drawKeyboard(); return; }
    else if (ev.title.length < 80) {
      var ch = k === "space" ? " " : (ev.shift ? k.toUpperCase() : k.toLowerCase());
      if (ch === " " && (!ev.title || / $/.test(ev.title))) return;
      ev.title += ch;
    }
    ev.shift = ev.title === "" || /[.?!] $/.test(ev.title);
    drawTitle();
    drawKeyboard();
    drawHead();
  }
  function drawTitle() {
    var t = $("bs-add-text");
    t.textContent = ev.title;
    t.classList.toggle("is-empty", !ev.title);
    $("bs-add-count").textContent = ev.title.length > 60 ? (80 - ev.title.length) + " letters left" : "";
  }
  function drawKeyboard() {
    var kb = $("bs-add-kb");
    kb.textContent = "";
    KB_ROWS.forEach(function (row) {
      var r = el("div", "bs-kb-row");
      Array.from(row).forEach(function (c) {
        var b = el("button", "bs-key", /[A-Z]/.test(c) ? (ev.shift ? c : c.toLowerCase()) : c);
        b.type = "button";
        b.dataset.k = c;
        r.append(b);
      });
      kb.append(r);
    });
    var last = el("div", "bs-kb-row");
    [["shift", "⇧ Shift"], ["space", "Space"], ["back", "⌫ Back"], ["clear", "Clear"]].forEach(function (k) {
      var b = el("button", "bs-key is-" + k[0], k[1]);
      b.type = "button";
      b.dataset.k = k[0];
      if (k[0] === "shift") b.setAttribute("aria-pressed", String(ev.shift));
      last.append(b);
    });
    kb.append(last);
  }
  function drawWhat() {
    drawTitle();
    drawKeyboard();
    var grid = $("bs-add-for");
    grid.textContent = "";
    people.forEach(function (p) {
      var on = ev.attendees.indexOf(p.id) >= 0;
      var b = el("button", "bs-for-chip");
      b.type = "button";
      b.setAttribute("aria-pressed", String(on));
      b.append(badge(p), el("span", "", p.name));
      b.addEventListener("click", function () {
        var i = ev.attendees.indexOf(p.id);
        if (i >= 0) ev.attendees.splice(i, 1); else ev.attendees.push(p.id);
        drawWhat();
        drawHead();
      });
      grid.append(b);
    });
  }

  // Step 3: which day.
  function drawDays() {
    var grid = $("bs-add-days");
    grid.textContent = "";
    var today = midnight(new Date(now()));
    var start = addDays(today, ev.dayOffset);
    for (var i = 0; i < 28; i++) {
      var d = addDays(start, i);
      var b = el("button", "bs-day-tile");
      b.type = "button";
      b.setAttribute("aria-pressed", String(!!ev.date && sameDay(d, ev.date)));
      var word = sameDay(d, today) ? "Today" : sameDay(d, addDays(today, 1)) ? "Tomorrow" : d.toLocaleDateString(undefined, { weekday: "short" });
      b.append(el("span", "bs-day-word", word), el("b", "", String(d.getDate())), el("span", "bs-day-month", d.toLocaleDateString(undefined, { month: "short" })));
      if (d.getDay() === 0 || d.getDay() === 6) b.classList.add("is-weekend");
      (function (day) { b.addEventListener("click", function () { ev.date = day; showStep(4); }); })(d);
      grid.append(b);
    }
    $("bs-add-days-prev").disabled = ev.dayOffset <= 0;
    $("bs-add-days-label").textContent = start.toLocaleDateString(undefined, { day: "numeric", month: "short" }) + " – " +
      addDays(start, 27).toLocaleDateString(undefined, { day: "numeric", month: "short" });
  }

  // Step 4: what time: the hour on a clock, the minutes, AM or PM, how long.
  function drawTime() {
    var face = $("bs-add-clock");
    if (!face.childElementCount) {
      var hand = svg("svg", { viewBox: "0 0 200 200", class: "bs-clock-hands", "aria-hidden": "true" });
      hand.append(svg("line", { x1: 100, y1: 100, x2: 100, y2: 30, class: "bs-hand", id: "bs-add-hand" }), svg("circle", { cx: 100, cy: 100, r: 7, class: "bs-hub" }));
      face.append(hand);
      for (var h = 1; h <= 12; h++) {
        var a = h / 12 * 2 * Math.PI;
        var b = el("button", "bs-hour", String(h));
        b.type = "button";
        b.dataset.hour = h;
        b.style.left = (50 + 40 * Math.sin(a)).toFixed(2) + "%";
        b.style.top = (50 - 40 * Math.cos(a)).toFixed(2) + "%";
        b.setAttribute("aria-label", h + " o’clock");
        face.append(b);
      }
      face.addEventListener("click", function (e) {
        var b = e.target.closest("[data-hour]");
        if (!b) return;
        ev.hour = +b.dataset.hour;
        ev.allDay = false;
        drawTime();
        drawHead();
      });
    }
    face.querySelectorAll("[data-hour]").forEach(function (b) { b.setAttribute("aria-pressed", String(+b.dataset.hour === ev.hour)); });
    var deg = ((ev.hour % 12) + ev.minute / 60) * 30;
    $("bs-add-hand").setAttribute("transform", "rotate(" + deg + " 100 100)");
    $("bs-add-hand").style.opacity = ev.hour ? 1 : 0;
    face.classList.toggle("is-off", ev.allDay);
    $("bs-add-minutes").querySelectorAll("[data-min]").forEach(function (b) { b.setAttribute("aria-pressed", String(+b.dataset.min === ev.minute)); b.disabled = ev.allDay; });
    $("bs-add-ampm").querySelectorAll("[data-pm]").forEach(function (b) { b.setAttribute("aria-pressed", String((b.dataset.pm === "1") === ev.pm)); b.disabled = ev.allDay; });
    $("bs-add-allday").setAttribute("aria-pressed", String(ev.allDay));
    var lens = $("bs-add-lengths");
    if (!lens.childElementCount) {
      LENGTHS_MIN.forEach(function (l) {
        var b = el("button", "bs-pill", l[1]);
        b.type = "button";
        b.dataset.len = l[0];
        lens.append(b);
      });
    }
    lens.querySelectorAll("[data-len]").forEach(function (b) { b.setAttribute("aria-pressed", String(+b.dataset.len === ev.minutes)); b.disabled = ev.allDay; });
    var sum = $("bs-add-summary");
    if (ev.allDay) sum.textContent = "All day";
    else if (ev.hour) { var t = eventTimes(); sum.textContent = timeText(t[0]) + " – " + timeText(t[1]) + " · " + lengthWord(ev.minutes); }
    else sum.textContent = "Tap the hour on the clock.";
  }

  function saveEvent() {
    var next = $("bs-add-next");
    next.disabled = true;
    var body = { member_id: ev.who, pin: ev.pin, title: ev.title.trim(), who: ev.attendees, date: ymd(ev.date), all_day: ev.allDay };
    if (!ev.allDay) {
      body.start = String(ev.hour % 12 + (ev.pm ? 12 : 0)).padStart(2, "0") + ":" + String(ev.minute).padStart(2, "0");
      body.minutes = ev.minutes;
    }
    postJSON("/api/big-screen/calendar/events", body).then(function (res) {
      if (!res.r.ok) {
        if (res.data.code === "wrong_pin" || res.data.code === "locked" || res.data.code === "no_pin") {
          ev.pin = "";
          showStep(1);
          pinAnswer(addPad, res.r, res.data);
          return;
        }
        $("bs-add-error").textContent = res.data.error || "Couldn’t add the event.";
        next.disabled = false;
        return;
      }
      ev.added = res.data.event;
      showStep("done");
      $("bs-add-done-title").textContent = "Added";
      $("bs-add-done-what").textContent = ev.title.trim();
      $("bs-add-done-when").textContent = whenLine();
      var left = Math.max(10, Math.min(60, (res.data.undo_seconds || 60) - 10));
      var undo = $("bs-add-undo");
      undo.hidden = false;
      undo.disabled = false;
      clearInterval(undoTimer);
      var tick = function () {
        undo.textContent = "↶ Undo (" + left + "s)";
        if (left-- <= 0) { clearInterval(undoTimer); undo.hidden = true; }
      };
      tick();
      undoTimer = setInterval(tick, 1000);
      $("bs-add-done-msg").textContent = res.data.saved_to === "beaconcal"
        ? "It’s on the family calendar, and in your calendar apps soon."
        : "It’s on the calendar for everyone.";
      loadCalCard();
      if (calView && !calView.hidden) showCal();
    }).catch(function () {
      $("bs-add-error").textContent = "Can’t reach the dashboard. Try again.";
      next.disabled = false;
    });
  }

  if (addEl) {
    addPad = makePinPad(function (pin) {
      var who = ev && ev.who;
      if (!who) return;
      postJSON("/api/big-screen/pin", { member_id: who, pin: pin }).then(function (res) {
        if (!ev || ev.who !== who || !pinAnswer(addPad, res.r, res.data)) return;
        ev.pin = pin;
        showStep(2);
      }).catch(function () { addPad.say("Can’t reach the dashboard. Try again.", true); });
    });
    $("bs-add-pad").append(addPad.el);
    $("bs-add-kb").addEventListener("click", function (e) {
      var b = e.target.closest("[data-k]");
      if (b) typeKey(b.dataset.k);
    });
    document.addEventListener("keydown", function (e) {
      if (!ev || addEl.hidden || ev.step !== 2 || e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "Backspace") { e.preventDefault(); typeKey("back"); }
      else if (e.key === "Enter") { if (ev.title.trim()) showStep(3); }
      else if (e.key.length === 1 && /[\w '.,?!&:-]/.test(e.key)) {
        e.preventDefault();
        if (e.key === " ") typeKey("space");
        else if (ev.title.length < 80) { ev.title += e.key; ev.shift = false; drawTitle(); drawKeyboard(); drawHead(); }
      }
    });
    $("bs-add-days-prev").addEventListener("click", function () { ev.dayOffset = Math.max(0, ev.dayOffset - 28); drawDays(); });
    $("bs-add-days-next").addEventListener("click", function () { if (ev.dayOffset < 336) { ev.dayOffset += 28; drawDays(); } });
    $("bs-add-minutes").addEventListener("click", function (e) {
      var b = e.target.closest("[data-min]");
      if (b) { ev.minute = +b.dataset.min; drawTime(); drawHead(); }
    });
    $("bs-add-ampm").addEventListener("click", function (e) {
      var b = e.target.closest("[data-pm]");
      if (b) { ev.pm = b.dataset.pm === "1"; drawTime(); drawHead(); }
    });
    $("bs-add-allday").addEventListener("click", function () { ev.allDay = !ev.allDay; drawTime(); drawHead(); });
    $("bs-add-lengths").addEventListener("click", function (e) {
      var b = e.target.closest("[data-len]");
      if (b) { ev.minutes = +b.dataset.len; drawTime(); drawHead(); }
    });
    $("bs-add-next").addEventListener("click", function () {
      if (ev.step === 4) saveEvent();
      else if (ev.step === 2 || ev.step === 3) showStep(ev.step + 1);
    });
    $("bs-add-back").addEventListener("click", function () {
      if (ev.step === 2) { ev.pin = ""; showStep(1); } else if (ev.step > 2) showStep(ev.step - 1);
    });
    $("bs-add-cancel").addEventListener("click", closeAdd);
    $("bs-add-home").addEventListener("click", function () { closeAdd(); closeCal(); });
    $("bs-add-another").addEventListener("click", function () { clearInterval(undoTimer); ev = freshEvent(true); showStep(ev.step); });
    $("bs-add-undo").addEventListener("click", function () {
      var undo = $("bs-add-undo");
      if (!ev || !ev.added) return;
      undo.disabled = true;
      postJSON("/api/big-screen/calendar/events/" + encodeURIComponent(ev.added.id) + "/undo", {}).then(function (res) {
        clearInterval(undoTimer);
        undo.hidden = true;
        $("bs-add-done-msg").textContent = res.r.ok ? "Taken back: it’s off the calendar." : (res.data.error || "Couldn’t take it back.");
        if (res.r.ok) { $("bs-add-done-title").textContent = "Undone"; loadCalCard(); if (calView && !calView.hidden) showCal(); }
      }).catch(function () { undo.disabled = false; });
    });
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
        else if (ev.target === "calendar") { loadCalCard(); if (calView && !calView.hidden) showCal(); }
        else if (ev.target === "map") document.dispatchEvent(new CustomEvent("bs:map-refresh"));
        else if (ev.target === "front") loadFront();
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
  loadCalCard();
  setInterval(loadCalCard, 5 * 60 * 1000);
  loadFront();
  setInterval(loadFront, 10 * 60 * 1000);
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      if (addEl && !addEl.hidden) closeAdd();
      else if (pinModal && !pinModal.hidden) closePinModal();
      else if (calView && !calView.hidden) closeCal();
      else if (taskSheet && !taskSheet.hidden) closeTaskSheet();
      else if (timersCard && !timersCard.hidden) closeTimersCard();
      else if (recipeSheet && !recipeSheet.hidden) closeRecipe();
      else { closeSheet(); closeNote(); }
    }
  });
  connectEvents();
  connectWS();
  // Coming back to a sleeping tablet: catch up straight away.
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { tickClock(); loadTasks(); loadNote(); loadPhoto(); loadCalCard(); loadFront(); }
  });
})();

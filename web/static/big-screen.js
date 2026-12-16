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
  // Two sources: the server's hub (webhook timers; it tracks them) and the
  // voice assistant's feed ("lva:" ids; it only says when a timer starts,
  // changes and rings, so this page counts down itself). The assistant
  // plays its own alarm, so only the hub's timers chime here.
  var hubTimers = [];
  var lvaTimers = {};
  var dismissed = {};
  var rang = {};
  var chips = $("bs-timer-chips");
  var timerList = $("bs-timer-list");
  var timerNote = $("bs-timers-note");
  var ringing = $("bs-ringing");
  var ringingLabel = $("bs-ringing-label");

  function fmt(ms) {
    var s = Math.max(0, Math.ceil(ms / 1000));
    var h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
    var mm = String(m).padStart(h ? 2 : 1, "0") + ":" + String(sec).padStart(2, "0");
    return h ? h + ":" + mm : mm;
  }

  function allTimers() {
    var t = now();
    var out = hubTimers.filter(function (tm) { return !dismissed[tm.id]; }).map(function (tm) {
      return { id: tm.id, label: tm.label, left: tm.ends - t, done: tm.ends <= t };
    });
    Object.keys(lvaTimers).forEach(function (id) {
      var tm = lvaTimers[id];
      if (tm.ringAt && Date.now() - tm.ringAt > RING_LIMIT) { delete lvaTimers[id]; return; }
      out.push({ id: id, label: tm.label, left: tm.ends - Date.now(), done: !!tm.ringAt });
    });
    return out;
  }

  function renderTimers() {
    var list = allTimers();
    chips.textContent = "";
    if (timerList) timerList.textContent = "";
    var ringingNow = [];
    list.forEach(function (tm) {
      if (tm.done) {
        if (tm.id.indexOf("lva:") !== 0 && !rang[tm.id]) { rang[tm.id] = true; chime(); }
        ringingNow.push(tm);
      }
      var chip = el("li", "bs-chip" + (tm.done ? " is-done" : ""));
      chip.append(tm.label + " ", el("b", "", tm.done ? "Done!" : fmt(tm.left)));
      chips.append(chip);
      if (timerList) {
        var li = el("li", "bs-timer" + (tm.done ? " is-done" : ""));
        li.append(el("span", "", tm.label), el("b", "", tm.done ? "Done!" : fmt(tm.left)));
        timerList.append(li);
      }
    });
    if (timerNote) timerNote.hidden = list.length > 0;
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
    lead.append(el("h1", "bs-paper-headline", headline));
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
    if (paperMinutes > 0 && idle > paperMinutes * 60000 && paper.hidden && announce.hidden &&
        ringing.hidden && voice === "idle" && !document.hidden) {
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
        hubTimers = (ev.timers || []).map(function (t) { return { id: t.id, label: t.label, ends: t.ends }; });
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
  connectEvents();
  connectWS();
  // Coming back to a sleeping tablet: catch up straight away.
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { tickClock(); loadTasks(); }
  });
})();

// The /big-screen wall display: clock, Donetick tasks, live events from
// the server (timers, announcements, refreshes, voice state over SSE) and
// the Talk to AI button (the voice assistant's WebSocket, or a POST to the
// server). No tokens ever reach this page.
(function () {
  "use strict";

  var body = document.body;
  var $ = function (id) { return document.getElementById(id); };
  var memberKey = "outpost.bigscreen.member";
  // The server's clock minus ours, from event timestamps.
  var skew = 0;
  var now = function () { return Date.now() + skew; };

  function store(get, value) {
    try {
      if (get) return window.localStorage.getItem(memberKey);
      window.localStorage.setItem(memberKey, value);
    } catch (e) { /* private mode: not remembered */ }
    return null;
  }

  // ---- Clock and date ---------------------------------------------------
  var clock = $("bs-clock");
  var dateEl = $("bs-date");
  var hour12 = (function () {
    try {
      return new Intl.DateTimeFormat(undefined, { hour: "numeric" }).resolvedOptions().hour12 !== false;
    } catch (e) { return true; }
  })();

  function tickClock() {
    var d = new Date(now());
    var h = d.getHours();
    var m = String(d.getMinutes()).padStart(2, "0");
    clock.textContent = "";
    if (hour12) {
      clock.append(String(h % 12 || 12) + ":" + m);
      var ap = document.createElement("span");
      ap.className = "bs-ampm";
      ap.textContent = h < 12 ? "AM" : "PM";
      clock.append(ap);
    } else {
      clock.append(String(h).padStart(2, "0") + ":" + m);
    }
    clock.setAttribute("datetime", d.toISOString());
    dateEl.textContent = d.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric" });
  }

  // ---- Tasks -------------------------------------------------------------
  var memberSel = $("bs-member");
  var taskList = $("bs-task-list");
  var taskNote = $("bs-tasks-note");
  var tasksOn = body.dataset.tasks === "1";
  var loadingTasks = null;
  var taskRetry = null;

  function note(el, text, error) {
    el.textContent = text || "";
    el.classList.toggle("is-error", !!error);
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
    if (!tasks.length) {
      note(taskNote, memberSel.value === "all" ? "Nothing to do. Nice!" : "Nothing on " + memberSel.selectedOptions[0].textContent + "’s list. Nice!");
      return;
    }
    var extra = (data.total || tasks.length) - tasks.length;
    note(taskNote, extra > 0 ? "And " + extra + " more in Donetick." : "");
    tasks.forEach(function (t) {
      var li = document.createElement("li");
      li.className = "bs-task";
      li.dataset.id = t.id;
      if (t.who_color) li.style.setProperty("--who", t.who_color);
      var text = document.createElement("div");
      var name = document.createElement("p");
      name.className = "bs-task-name";
      name.textContent = t.name;
      text.append(name);
      var meta = document.createElement("p");
      meta.className = "bs-task-meta";
      if (t.due_label) {
        var due = document.createElement("time");
        due.dateTime = t.due;
        due.textContent = t.due_label;
        if (t.overdue) due.className = "is-overdue";
        meta.append(due);
      }
      if (t.who && memberSel.value === "all") {
        var who = document.createElement("span");
        who.className = "bs-who";
        who.textContent = t.who;
        meta.append(who);
      }
      if (meta.childNodes.length) text.append(meta);
      var done = document.createElement("button");
      done.type = "button";
      done.className = "bs-done";
      done.textContent = "Done";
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

  function loadTasks() {
    if (!tasksOn) return;
    clearTimeout(taskRetry);
    if (loadingTasks) loadingTasks.abort();
    var ctl = new AbortController();
    loadingTasks = ctl;
    fetch("/api/big-screen/tasks?member=" + encodeURIComponent(memberSel.value), { signal: ctl.signal, cache: "no-store" })
      .then(function (r) {
        if (r.status === 404) {
          // Turned off, or that person left the roster: start again.
          window.location.reload();
          return null;
        }
        return r.json();
      })
      .then(function (data) {
        if (!data) return;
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
      body: "{}"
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

  if (memberSel) {
    var saved = store(true);
    if (saved && memberSel.querySelector('option[value="' + CSS.escape(saved) + '"]')) memberSel.value = saved;
    memberSel.addEventListener("change", function () {
      store(false, memberSel.value);
      taskList.textContent = "";
      note(taskNote, "Loading tasks…");
      loadTasks();
    });
  }

  // ---- Timers ------------------------------------------------------------
  var timers = [];
  var chips = $("bs-timer-chips");
  var timerList = $("bs-timer-list");
  var timerNote = $("bs-timers-note");
  var rang = {};

  function fmt(ms) {
    var s = Math.max(0, Math.ceil(ms / 1000));
    var h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
    var mm = String(m).padStart(h ? 2 : 1, "0") + ":" + String(sec).padStart(2, "0");
    return h ? h + ":" + mm : mm;
  }

  function renderTimers() {
    var t = now();
    chips.textContent = "";
    if (timerList) timerList.textContent = "";
    timers.forEach(function (tm) {
      var left = tm.ends - t;
      var done = left <= 0;
      if (done && !rang[tm.id]) { rang[tm.id] = true; chime(); }
      var chip = document.createElement("li");
      chip.className = "bs-chip" + (done ? " is-done" : "");
      var b = document.createElement("b");
      b.textContent = done ? "Done!" : fmt(left);
      chip.append(tm.label + " ", b);
      chips.append(chip);
      if (timerList) {
        var li = document.createElement("li");
        li.className = "bs-timer" + (done ? " is-done" : "");
        var span = document.createElement("span");
        span.textContent = tm.label;
        var big = document.createElement("b");
        big.textContent = done ? "Done!" : fmt(left);
        li.append(span, big);
        timerList.append(li);
      }
    });
    if (timerNote) timerNote.hidden = timers.length > 0;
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
  function showAnnouncement(text, seconds) {
    announceText.textContent = text;
    announce.hidden = false;
    clearTimeout(announceTimer);
    announceTimer = setTimeout(function () { announce.hidden = true; }, (seconds || 12) * 1000);
  }
  announce.addEventListener("click", function () { announce.hidden = true; });

  // ---- Voice state and the Talk button --------------------------------------
  var talk = $("bs-talk");
  var talkState = $("bs-talk-state");
  var labels = { idle: "Ready", listening: "Listening…", thinking: "Thinking…", speaking: "Speaking…" };
  var canTalk = body.dataset.talk === "1";
  var stateReset = null;

  function setVoice(state) {
    if (!labels[state]) return;
    talk.dataset.state = state;
    if (!talk.disabled) talkState.textContent = labels[state];
    clearTimeout(stateReset);
    // A lost "idle" mustn't leave the button spinning forever.
    if (state !== "idle") stateReset = setTimeout(function () { setVoice("idle"); }, 60000);
  }

  var ws = null;
  var wsURL = body.dataset.voiceWs;
  var wsDelay = 2000;
  function connectWS() {
    if (!wsURL) return;
    try { ws = new WebSocket(wsURL); } catch (e) { return; }
    ws.addEventListener("open", function () { wsDelay = 2000; talk.disabled = false; setVoice("idle"); });
    ws.addEventListener("message", function (e) {
      // Plain "listening", or JSON like {"state":"listening"} / {"type":"state","state":...}.
      var state = String(e.data || "").trim().toLowerCase();
      try {
        var msg = JSON.parse(e.data);
        if (msg && typeof msg === "object") state = String(msg.state || msg.status || msg.event || "").toLowerCase();
      } catch (err) { /* plain text */ }
      setVoice(state);
    });
    ws.addEventListener("close", function () {
      ws = null;
      if (!canTalk) { talk.disabled = true; talkState.textContent = "Voice assistant offline"; }
      setTimeout(connectWS, wsDelay);
      wsDelay = Math.min(wsDelay * 2, 60000);
    });
  }

  talk.addEventListener("click", function () {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: "talk", action: "start", source: "outpost-hub" }));
      setVoice("listening");
      return;
    }
    if (!canTalk) return;
    setVoice("listening");
    fetch("/api/big-screen/voice/talk", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" })
      .then(function (r) {
        if (r.status === 429) return;
        if (!r.ok) throw new Error();
      })
      .catch(function () {
        setVoice("idle");
        talkState.textContent = "The assistant didn’t answer";
      });
  });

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
        timers = (ev.timers || []).map(function (t) { return { id: t.id, label: t.label, ends: t.ends }; });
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
  setInterval(function () { tickClock(); if (timers.length) renderTimers(); }, 1000);
  renderTimers();
  loadTasks();
  connectEvents();
  connectWS();
  // Coming back to a sleeping tablet: catch up straight away.
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { tickClock(); loadTasks(); }
  });
})();

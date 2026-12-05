// Outpost Hub: header add-ons (Admin panel → Add-ons).
//
// Time & Date: shows the visitor's local time and date next to the title,
// formatted by the browser (Intl.DateTimeFormat) in the visitor's own time
// zone. It redraws once a minute, on the minute, with one timer; nothing
// is fetched from the server. The page only loads this script while the
// clock is on.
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
      el.setAttribute("datetime", now.getFullYear() + "-" + pad(now.getMonth() + 1) + "-" + pad(now.getDate()) +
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
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", setupClock);
  else setupClock();
})();

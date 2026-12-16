// Edit mode: rename and reorder groups, move cards, hide and restore them.
// The dashboard itself never depends on this script.
(function () {
  "use strict";

  var startBtn, actions, saveBtn, cancelBtn, bar, errBox, editor, dashboard, search;
  var adminBtn, signoutBtn, signinDlg, adminDlg, setupDlg;
  var afterSignIn = null; // what to do once signed in
  var state = null; // working copy while editing; null when not editing
  var dirty = false;
  var saving = false;
  var dragHost = null;
  var nextGroupId = 1;
  var cardsSaved = false; // a custom card was added, changed or deleted while editing

  document.addEventListener("DOMContentLoaded", function () {
    startBtn = document.getElementById("edit-start");
    actions = document.getElementById("edit-actions");
    saveBtn = document.getElementById("edit-save");
    cancelBtn = document.getElementById("edit-cancel");
    bar = document.getElementById("edit-bar");
    errBox = document.getElementById("edit-error");
    editor = document.getElementById("editor");
    dashboard = document.getElementById("dashboard");
    search = document.getElementById("filter");
    if (!startBtn || !editor) return;

    adminBtn = document.getElementById("admin-open");
    signoutBtn = document.getElementById("signout");
    startBtn.hidden = false;
    startBtn.addEventListener("click", function () {
      if (signedIn()) start();
      else openSignIn(start);
    });
    adminBtn.addEventListener("click", openAdmin);
    signoutBtn.addEventListener("click", signOut);
    setupSignIn();
    setupFirstRun();
    setupAdmin();
    updateAuthUI();
    cancelBtn.addEventListener("click", cancel);
    saveBtn.addEventListener("click", save);
    window.addEventListener("beforeunload", function (e) {
      if (state && dirty && !saving) { e.preventDefault(); e.returnValue = ""; }
    });
    setupIconDialog();
    setupRiveDialog();
    setupCardDialog();
    // A fresh install: ask for the admin password straight away.
    if (setupRequired()) openSetup(null);
    document.addEventListener("keydown", function (e) {
      // Esc in the icon dialog closes only the dialog.
      if (document.querySelector("dialog[open]")) return;
      if (e.key === "Escape" && state && !e.defaultPrevented &&
          !(e.target && e.target.matches && e.target.matches("input, select"))) cancel();
    });
  });

  // ---- entering and leaving edit mode ----

  function start() {
    startBtn.disabled = true;
    fetch("/api/layout", { headers: { Accept: "application/json" }, cache: "no-store" })
      .then(function (r) {
        if (r.status === 401) {
          setSignedIn(false);
          openSignIn(start);
          return null;
        }
        if (!r.ok) throw new Error("Couldn’t load the layout (" + r.status + ").");
        return r.json();
      })
      .then(function (data) {
        if (!data) return;
        state = fromServer(data);
        dirty = false;
        setMode(true);
        render();
        var first = editor.querySelector(".group-name");
        if (first) first.focus();
      })
      .catch(function (err) {
        window.alert(err.message + " Try again in a moment.");
      })
      .then(function () { startBtn.disabled = false; });
  }

  function cancel() {
    if (!state || saving) return;
    if (dirty && !window.confirm("Discard your unsaved layout changes?")) return;
    state = null;
    dirty = false;
    if (cardsSaved) {
      // Custom cards are saved as soon as they're added or changed; show them.
      location.reload();
      return;
    }
    setMode(false);
    startBtn.focus();
  }

  function setMode(on, keepError) {
    document.body.classList.toggle("editing", on);
    startBtn.hidden = on;
    actions.hidden = !on;
    bar.hidden = !on && !keepError;
    editor.hidden = !on;
    dashboard.hidden = on;
    if (search) search.disabled = on || (!document.querySelector(".card") && search.dataset.bookmarks !== "on");
    if (!keepError) showError("");
    if (!on) editor.innerHTML = "";
    updateAuthUI();
  }

  function showError(msg, withReload) {
    errBox.classList.remove("is-notice");
    errBox.textContent = "";
    errBox.hidden = !msg;
    if (!msg) return;
    errBox.appendChild(document.createTextNode(msg + " "));
    if (withReload) {
      var b = el("button", { type: "button", class: "btn btn-small" }, "Reload");
      b.addEventListener("click", function () { dirty = false; location.reload(); });
      errBox.appendChild(b);
    }
    bar.hidden = false;
  }

  // ---- state ----

  function fromServer(d) {
    var tabs = d.tabs && d.tabs.enabled ? {
      list: (d.tabs.tabs || []).map(function (t) { return { id: t.id, name: t.name }; }),
      def: d.tabs.default_tab
    } : null;
    return {
      version: d.version,
      defaultGroup: d.default_group,
      tabs: tabs,
      // The tab being edited: the one open on the dashboard.
      activeTab: tabs ? openTab(tabs) : "",
      showHidden: false,
      groups: (d.groups || []).map(function (g) {
        return { id: nextGroupId++, orig: g.name, name: g.name, items: g.services.map(item) };
      }),
      hidden: (d.hidden || []).map(item)
    };
  }

  function item(s) {
    return {
      host: s.host, name: s.name, origName: s.name, icon: s.icon || "", iconRef: s.icon_ref || "", iconChanged: false,
      riveAsset: s.rive_asset || "", riveLoop: s.rive_loop || "", riveEnabled: s.rive_enabled !== false,
      riveState: s.rive_state || "", riveChanged: false,
      description: s.description || "", group: s.group,
      custom: !!s.custom, id: s.id || "", url: s.url || "", domain: s.domain || "",
      tab: s.tab || "", origTab: s.tab || ""
    };
  }

  // ---- tabs (the Tabs add-on) ----
  //
  // Groups are shared by all tabs; Edit mode shows the cards on one tab at
  // a time, with the groups that have cards there (and empty ones). Each
  // card's Tab menu moves it to another tab.

  function openTab(tabs) {
    var open = document.querySelector(".dash-tab.is-active");
    var id = open ? open.dataset.tab : "";
    return tabs.list.some(function (t) { return t.id === id; }) ? id : (tabs.list[0] ? tabs.list[0].id : "");
  }

  function onTab(it) { return !state.tabs || it.tab === state.activeTab; }

  function tabItems(g) { return state.tabs ? g.items.filter(onTab) : g.items; }

  // Groups shown on the open tab: those with cards there, and empty ones.
  function shownGroups() {
    if (!state.tabs) return state.groups;
    return state.groups.filter(function (g) { return !g.items.length || g.items.some(onTab); });
  }

  function tabName(id) {
    var t = state.tabs && state.tabs.list.filter(function (x) { return x.id === id; })[0];
    return t ? t.name : id;
  }

  function switchTab(id, focusKey) {
    state.activeTab = id;
    render(focusKey || "tab:" + id);
  }

  function changedTabs() {
    var out = {};
    if (!state.tabs) return out;
    allItems().forEach(function (it) {
      if (it.tab !== it.origTab) out[it.host] = it.tab;
    });
    return out;
  }

  function tabStrip() {
    var counts = {};
    state.groups.forEach(function (g) {
      g.items.forEach(function (it) { counts[it.tab] = (counts[it.tab] || 0) + 1; });
    });
    var list = el("div", { class: "dash-tablist", role: "tablist", "aria-label": "Tabs" });
    state.tabs.list.forEach(function (t, i) {
      var on = t.id === state.activeTab;
      var b = el("button", {
        type: "button", role: "tab", class: "dash-tab" + (on ? " is-active" : ""), "aria-selected": String(on),
        "data-focus": "tab:" + t.id, tabindex: on ? "0" : "-1"
      }, [el("span", { class: "dash-tab-name" }, t.name), el("span", { class: "dash-tab-count" }, String(counts[t.id] || 0))]);
      b.addEventListener("click", function () { switchTab(t.id); });
      b.addEventListener("keydown", function (e) {
        var n = state.tabs.list.length;
        var to = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? n - 1 : null;
        if (to === null) return;
        e.preventDefault();
        switchTab(state.tabs.list[(to + n) % n].id);
      });
      list.appendChild(b);
    });

    // + New tab: saved straight away, like custom cards.
    var add = el("button", { type: "button", class: "btn btn-small add-tab", "data-focus": "addtab" }, "+ New tab");
    add.addEventListener("click", function () {
      var form = el("form", { class: "tabs-admin-add add-tab" });
      var input = el("input", { type: "text", maxlength: "40", "aria-label": "Name of the new tab", placeholder: "Tab name",
        "data-focus": "newtab", spellcheck: "false", class: "group-name" });
      var ok = el("button", { type: "submit", class: "btn btn-small btn-primary" }, "Add");
      var no = el("button", { type: "button", class: "btn btn-small" }, "Cancel");
      no.addEventListener("click", function () { render("addtab"); });
      input.addEventListener("keydown", function (e) { if (e.key === "Escape") { e.preventDefault(); render("addtab"); } });
      form.addEventListener("submit", function (e) {
        e.preventDefault();
        addTab(input.value, [input, ok, no]);
      });
      form.appendChild(input);
      form.appendChild(ok);
      form.appendChild(no);
      add.replaceWith(form);
      input.focus();
    });
    list.appendChild(add);

    return el("nav", { class: "dash-tabs edit-tabs", "aria-label": "Tabs" }, [
      list
    ]);
  }

  function addTab(raw, controls) {
    var name = raw.trim();
    if (!name) { showError("Give the new tab a name."); return; }
    if (name.length > 40) { showError("Tab names can be 40 characters at most."); return; }
    if (state.tabs.list.some(function (t) { return t.name.toLowerCase() === name.toLowerCase(); })) {
      showError("There’s already a tab called “" + name + "”.");
      return;
    }
    controls.forEach(function (c) { c.disabled = true; });
    var before = state.tabs.list.map(function (t) { return t.id; });
    var body = {
      version: state.version,
      tabs: state.tabs.list.map(function (t) { return { id: t.id, name: t.name }; }).concat([{ name: name }])
    };
    fetch("/api/tabs", {
      method: "PUT",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify(body)
    })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (r.status === 401) {
            setSignedIn(false);
            openSignIn(null);
            throw new Error("Your session ended. Sign in again, then add the tab once more.");
          }
          if (!r.ok) {
            var e = new Error(d.error || "Couldn’t add the tab (" + r.status + ").");
            e.conflict = r.status === 409;
            throw e;
          }
          return d;
        });
      })
      .then(function (d) {
        if (!state) return;
        state.version = d.version;
        cardsSaved = true; // Cancel reloads, so the dashboard shows the new tab
        state.tabs.list = d.tabs.map(function (t) { return { id: t.id, name: t.name }; });
        var added = state.tabs.list.filter(function (t) { return before.indexOf(t.id) < 0; })[0];
        switchTab(added ? added.id : state.activeTab);
        showNotice("Tab “" + name + "” added. Move cards here with their Tab menu, or add a card.");
      })
      .catch(function (err) {
        controls.forEach(function (c) { c.disabled = false; });
        showError(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so the tab wasn’t added." : err.message, err.conflict);
      });
  }

  function tabSelect(it) {
    var s = el("select", { class: "group-select tab-select", "aria-label": "Move “" + it.name + "” to tab", "data-focus": "tabsel:" + it.host,
      title: "Tab" });
    state.tabs.list.forEach(function (t) {
      var opt = el("option", { value: t.id }, "Tab: " + t.name);
      if (t.id === it.tab) opt.selected = true;
      s.appendChild(opt);
    });
    s.addEventListener("change", function () {
      it.tab = s.value;
      changed("tab:" + state.activeTab);
      showNotice("Moved “" + it.name + "” to the " + tabName(it.tab) + " tab. Save changes to keep it there.");
    });
    return s;
  }

  function findItem(host) {
    for (var i = 0; i < state.groups.length; i++) {
      var items = state.groups[i].items;
      for (var j = 0; j < items.length; j++) {
        if (items[j].host === host) return { list: items, index: j, group: state.groups[i] };
      }
    }
    for (var k = 0; k < state.hidden.length; k++) {
      if (state.hidden[k].host === host) return { list: state.hidden, index: k, group: null };
    }
    return null;
  }

  function groupById(id) {
    for (var i = 0; i < state.groups.length; i++) if (state.groups[i].id === id) return state.groups[i];
    return null;
  }

  function changed(focusKey) {
    dirty = true;
    showError("");
    render(focusKey);
  }

  // Moves a card to group g (null = hidden) at index (default: end).
  function moveTo(host, g, index) {
    var at = findItem(host);
    if (!at) return;
    var it = at.list.splice(at.index, 1)[0];
    var list = g ? g.items : state.hidden;
    if (g) it.group = g.name;
    // Cards are only moved into a group on the tab being edited.
    if (g && state.tabs) it.tab = state.activeTab;
    if (index == null || index > list.length) index = list.length;
    list.splice(index, 0, it);
  }

  function shift(host, delta) {
    var at = findItem(host);
    var to = at.index + delta;
    // Step over cards on other tabs: they aren't on screen.
    while (state.tabs && to >= 0 && to < at.list.length && !onTab(at.list[to])) to += delta;
    if (to < 0 || to >= at.list.length) return;
    var it = at.list.splice(at.index, 1)[0];
    at.list.splice(to, 0, it);
    var shown = at.group ? tabItems(at.group) : at.list;
    changed(focusKeyFor(delta < 0 ? "up" : "down", host, shown.indexOf(it), shown.length));
  }

  // After a move, keep focus on the same control, or its twin at the edge.
  function focusKeyFor(dir, host, index, len) {
    if (dir === "up" && index === 0) return "down:" + host;
    if (dir === "down" && index === len - 1) return "up:" + host;
    return dir + ":" + host;
  }

  function shiftGroup(g, delta) {
    // Groups are shared by all tabs: swap places with the next group
    // shown on this tab.
    var shown = shownGroups();
    var si = shown.indexOf(g);
    var other = shown[si + delta];
    if (!other) return;
    var to = state.groups.indexOf(other);
    state.groups.splice(state.groups.indexOf(g), 1);
    state.groups.splice(to, 0, g);
    var dir = delta < 0 ? "gup" : "gdown";
    if (si + delta === 0) dir = "gdown";
    if (si + delta === shown.length - 1) dir = "gup";
    changed(dir + ":" + g.id);
  }

  function addGroup() {
    var base = "New group", name = base, n = 2;
    while (state.groups.some(function (g) { return g.name.trim() === name; })) name = base + " " + n++;
    var g = { id: nextGroupId++, orig: null, name: name, items: [] };
    state.groups.push(g);
    changed("gname:" + g.id);
    var input = editor.querySelector('[data-focus="gname:' + g.id + '"]');
    if (input) input.select();
  }

  // Group a restored card goes to by default: its old group, else the
  // default group, else the first one.
  function restoreTarget(it) {
    var names = [it.group, state.defaultGroup];
    for (var n = 0; n < names.length; n++) {
      for (var i = 0; i < state.groups.length; i++) {
        var g = state.groups[i];
        if (g.name.trim() === names[n] || g.orig === names[n]) return g;
      }
    }
    return state.groups[0] || null;
  }

  function restore(host, g) {
    if (!g) {
      var at = findItem(host);
      g = { id: nextGroupId++, orig: null, name: at.list[at.index].group || state.defaultGroup || "Services", items: [] };
      state.groups.push(g);
    }
    moveTo(host, g);
    changed("hide:" + host);
  }

  // ---- saving ----

  function save() {
    if (!state || saving) return;
    showError("");
    var longName = allItems().filter(function (it) { return it.name.trim().length > 100; })[0];
    if (longName) {
      showError("“" + longName.name.slice(0, 20) + "…” is too long for a name (100 characters max).");
      var ni = editor.querySelector('[data-focus="name:' + longName.host + '"]');
      if (ni) ni.focus();
      return;
    }
    var seen = {};
    for (var i = 0; i < state.groups.length; i++) {
      var g = state.groups[i];
      var name = g.name.trim();
      var problem = !name ? "Group names can’t be blank."
        : name.length > 64 ? "“" + name.slice(0, 20) + "…” is too long (64 characters max)."
        : seen[name] ? "There are two groups called “" + name + "”. Rename one of them."
        : "";
      if (problem) {
        showError(problem);
        var input = editor.querySelector('[data-focus="gname:' + g.id + '"]');
        if (input) input.focus();
        return;
      }
      seen[name] = true;
    }

    var body = {
      version: state.version,
      renames: state.groups
        .filter(function (g) { return g.orig !== null && g.orig !== g.name.trim(); })
        .map(function (g) { return { from: g.orig, to: g.name.trim() }; }),
      groups: state.groups.map(function (g) {
        return { name: g.name.trim(), services: g.items.map(function (it) { return it.host; }) };
      }),
      hidden: state.hidden.map(function (it) { return it.host; }),
      icons: changedIcons(),
      names: changedNames(),
      rive: changedRive(),
      tabs: changedTabs()
    };

    saving = true;
    saveBtn.disabled = cancelBtn.disabled = true;
    saveBtn.textContent = "Saving…";
    fetch("/api/layout", {
      method: "PUT",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify(body)
    })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (data) {
          if (r.ok) {
            dirty = false;
            if (state.tabs) {
              // Come back to the tab that was being edited.
              try { history.replaceState(null, "", "?tab=" + encodeURIComponent(state.activeTab)); } catch (e) {}
            }
            location.reload();
            return;
          }
          if (r.status === 401) {
            // Keep the edits: sign in again, then save once more.
            setSignedIn(false);
            showError("Your session ended. Sign in again, then click Save changes.");
            openSignIn(null);
            return;
          }
          showError(data.error || "Saving failed (" + r.status + ").", r.status === 409);
        });
      })
      .catch(function () {
        showError("Couldn’t reach Outpost Hub, so nothing was saved. Check the connection and try again.");
      })
      .then(function () {
        saving = false;
        saveBtn.disabled = cancelBtn.disabled = false;
        saveBtn.textContent = "Save changes";
      });
  }

  // ---- rendering ----

  function render(focusKey) {
    var frag = document.createDocumentFragment();
    var groupOptions = state.groups.map(function (g) { return { id: g.id, name: g.name.trim() || "(unnamed)" }; });
    var groups = shownGroups();
    if (state.tabs) frag.appendChild(tabStrip());

    groups.forEach(function (g, gi) {
      var items = tabItems(g);
      var nameInput = el("input", {
        type: "text", class: "group-name", value: g.name, maxlength: "64",
        "aria-label": "Group name", "data-focus": "gname:" + g.id, spellcheck: "false"
      });
      nameInput.addEventListener("input", function () {
        g.name = nameInput.value;
        dirty = true;
        // Keep the "move to" menus in step without re-rendering mid-typing.
        editor.querySelectorAll('option[value="' + g.id + '"]').forEach(function (o) {
          o.textContent = g.name.trim() || "(unnamed)";
        });
      });
      nameInput.addEventListener("keydown", function (e) {
        if (e.key === "Enter") { e.preventDefault(); nameInput.blur(); }
        if (e.key === "Escape" && g.orig !== null) {
          e.preventDefault();
          nameInput.value = g.name = g.orig;
          nameInput.dispatchEvent(new Event("input"));
        }
      });

      var head = el("div", { class: "group-head" }, [
        nameInput,
        el("span", { class: "group-count" }, items.length + (items.length === 1 ? " card" : " cards")),
        iconButton("↑", "Move group “" + g.name + "” up", "gup:" + g.id, gi === 0, function () { shiftGroup(g, -1); }),
        iconButton("↓", "Move group “" + g.name + "” down", "gdown:" + g.id, gi === groups.length - 1, function () { shiftGroup(g, 1); })
      ]);

      var grid = el("ul", { class: "grid edit-grid", "aria-label": "Cards in " + (g.name || "group") });
      items.forEach(function (it, i) {
        grid.appendChild(cardEditor(it, g, i, groupOptions, items));
      });
      if (!items.length) {
        grid.appendChild(el("li", { class: "drop-empty" },
          g.orig === null ? "Drag cards here, or pick this group in a card’s menu."
            : "Empty. This group disappears when you save."));
      }
      dropZone(grid, g);

      frag.appendChild(el("section", { class: "group edit-group" }, [head, grid]));
    });

    if (state.tabs && !groups.some(function (g) { return g.items.length; })) {
      frag.appendChild(el("p", { class: "edit-tab-note" },
        "No cards on the " + tabName(state.activeTab) + " tab yet. Open another tab and pick “Tab: " + tabName(state.activeTab) +
        "” in a card’s menu, or add a card here."));
    }

    var addBtn = el("button", { type: "button", class: "btn add-group", "data-focus": "addgroup" }, "+ Add group");
    addBtn.addEventListener("click", addGroup);
    frag.appendChild(addBtn);

    // Hidden cards.
    var n = state.hidden.length;
    var toggle = el("button", {
      type: "button", class: "btn hidden-toggle", "aria-expanded": String(state.showHidden),
      "data-focus": "togglehidden"
    }, (state.showHidden ? "Hide hidden cards" : "Show hidden") + " (" + n + ")");
    toggle.addEventListener("click", function () {
      state.showHidden = !state.showHidden;
      render("togglehidden");
    });
    var hiddenSection = el("section", { class: "group hidden-group" }, [toggle]);
    if (state.showHidden) {
      var hgrid = el("ul", { class: "grid edit-grid", "aria-label": "Hidden cards" });
      state.hidden.forEach(function (it) { hgrid.appendChild(hiddenCard(it, groupOptions)); });
      if (!n) hgrid.appendChild(el("li", { class: "drop-empty" }, "Nothing is hidden. Drag a card here to hide it."));
      dropZone(hgrid, null);
      hiddenSection.appendChild(hgrid);
    }
    frag.appendChild(hiddenSection);

    // Add card: always last, below everything else in Edit mode.
    var addCard = el("button", { type: "button", id: "add-card", class: "btn btn-primary add-card", "data-focus": "addcard" },
      state.tabs ? "+ Add card to " + tabName(state.activeTab) : "+ Add card");
    addCard.addEventListener("click", function () { openCardDialog(null); });
    frag.appendChild(el("div", { class: "add-card-row" }, [addCard]));

    editor.textContent = "";
    editor.appendChild(frag);
    attachIconFallbacks(editor);

    if (focusKey) {
      var f = editor.querySelector('[data-focus="' + focusKey + '"]');
      if (f) f.focus();
    }
  }

  function cardEditor(it, g, i, groupOptions, shown) {
    var select = groupSelect(groupOptions, g.id, "Move “" + it.name + "” to group", "group:" + it.host);
    select.addEventListener("change", function () {
      var target = groupById(Number(select.value));
      if (target && target !== g) {
        moveTo(it.host, target);
        changed("group:" + it.host);
      }
    });
    var hide = el("button", { type: "button", class: "btn btn-small", "data-focus": "hide:" + it.host,
      "aria-label": "Hide “" + it.name + "”" }, "Hide");
    hide.addEventListener("click", function () {
      moveTo(it.host, null);
      // Focus the next card's Hide button so hiding several is quick.
      var rest = tabItems(g);
      var next = rest[i] || rest[i - 1];
      changed(next ? "hide:" + next.host : "togglehidden");
    });

    var li = el("li", { class: "card edit-card", draggable: "true", "data-host": it.host }, [
      cardBody(it, true),
      el("div", { class: "card-controls" }, [
        iconButton("↑", "Move “" + it.name + "” up", "up:" + it.host, i === 0, function () { shift(it.host, -1); }),
        iconButton("↓", "Move “" + it.name + "” down", "down:" + it.host, i === shown.length - 1, function () { shift(it.host, 1); }),
        riveButton(it),
        it.custom ? cardEditButton(it) : null,
        select,
        state.tabs ? tabSelect(it) : null,
        hide
      ])
    ]);
    draggable(li, it.host);
    return li;
  }

  function hiddenCard(it, groupOptions) {
    var target = restoreTarget(it);
    var select = groupSelect(groupOptions, target ? target.id : null, "Group to restore “" + it.name + "” to", "group:" + it.host);
    var btn = el("button", { type: "button", class: "btn btn-small btn-primary", "data-focus": "hide:" + it.host,
      "aria-label": "Show “" + it.name + "” again" }, "Unhide");
    btn.addEventListener("click", function () {
      restore(it.host, groupById(Number(select.value)));
    });
    var li = el("li", { class: "card edit-card is-hidden", draggable: "true", "data-host": it.host }, [
      cardBody(it),
      el("div", { class: "card-controls" }, (state.groups.length ? [select, btn] : [btn])
        .concat(it.custom ? [cardEditButton(it)] : []))
    ]);
    draggable(li, it.host);
    return li;
  }

  function cardBody(it, editableIcon) {
    var icon = iconBadge(it.name, it.icon);
    if (editableIcon) {
      var btn = el("button", { type: "button", class: "icon-edit", "data-focus": "icon:" + it.host,
        "aria-label": "Change icon for “" + it.name + "”", title: "Change icon" }, [icon]);
      btn.addEventListener("click", function () { openIconDialog(it); });
      icon = btn;
    }
    var nameEl;
    if (editableIcon && !it.custom) {
      nameEl = el("input", {
        type: "text", class: "name name-input", value: it.name, maxlength: "100", spellcheck: "false",
        "aria-label": "Name of " + it.host, "data-focus": "name:" + it.host,
        placeholder: "Automatic name"
      });
      nameEl.addEventListener("input", function () {
        it.name = nameEl.value;
        dirty = true;
      });
      nameEl.addEventListener("keydown", function (e) {
        if (e.key === "Enter") { e.preventDefault(); nameEl.blur(); }
        if (e.key === "Escape") { e.preventDefault(); nameEl.value = it.name = it.origName; }
      });
      // Don't start a card drag while selecting text in the box.
      nameEl.addEventListener("mousedown", function (e) { e.stopPropagation(); });
    } else {
      nameEl = el("span", { class: "name" }, it.name);
    }
    var text = el("span", { class: "text" }, [nameEl]);
    if (it.description) text.appendChild(el("span", { class: "desc" }, it.description));
    if (it.custom) {
      // A custom card's title is changed in its Edit dialog.
      text.appendChild(el("span", { class: "host", title: it.url }, it.domain || it.url));
    } else {
      text.appendChild(el("span", { class: "host" }, it.host));
    }
    return el("div", { class: "card-body" }, [icon, text]);
  }

  function groupSelect(options, selectedId, label, focus) {
    var s = el("select", { class: "group-select", "aria-label": label, "data-focus": focus });
    options.forEach(function (o) {
      var opt = el("option", { value: String(o.id) }, o.name);
      if (o.id === selectedId) opt.selected = true;
      s.appendChild(opt);
    });
    return s;
  }

  function iconButton(text, label, focus, disabled, onClick) {
    var b = el("button", { type: "button", class: "icon-btn icon-btn-small", "aria-label": label, title: label, "data-focus": focus }, text);
    b.disabled = disabled;
    b.addEventListener("click", onClick);
    return b;
  }

  function iconBadge(name, src) {
    var icon = el("span", { class: "icon", "data-letter": initial(name) });
    if (src) icon.appendChild(el("img", { src: src, alt: "", width: "40", height: "40" }));
    return icon;
  }

  // ---- custom cards (Add card / Edit card) ----
  //
  // Custom cards are saved through /api/cards as soon as the dialog is
  // submitted, against the version the editor started from, and the
  // editor's working copy follows along, so unsaved layout changes are
  // kept. Moving, hiding and icons then work like any other card.

  var cardDlg = null, cardItem = null, cardBusy = false, cardIconSeq = 0;

  function cpart(role) { return cardDlg.querySelector('[data-role="' + role + '"]'); }
  function cfield(name) { return cardDlg.querySelector('[name="' + name + '"]'); }

  function cardEditButton(it) {
    return iconButton("✎", "Edit “" + it.name + "”", "cardedit:" + it.host, false, function () { openCardDialog(it); });
  }

  function cardError(msg) {
    var box = cpart("error");
    box.textContent = msg;
    box.hidden = !msg;
  }

  function cardStatus(msg) { cpart("status").textContent = msg; }

  function setupCardDialog() {
    cardDlg = document.getElementById("card-dialog");
    if (!cardDlg) return;
    cpart("form").addEventListener("submit", function (e) {
      e.preventDefault();
      submitCard();
    });
    cpart("cancel").addEventListener("click", function () { cardDlg.close("cancel"); });
    cpart("delete").addEventListener("click", deleteCard);
    cfield("icon").addEventListener("input", showCardIcon);
    ["title", "url"].forEach(function (n) { cfield(n).addEventListener("input", function () { cardError(""); }); });
    cfield("title").addEventListener("input", showCardIcon);
    cpart("icon-file").addEventListener("change", function () {
      var f = cpart("icon-file").files[0];
      if (f) uploadCardIcon(f);
    });
    cardDlg.addEventListener("close", function () {
      var it = cardItem;
      cardItem = null;
      cardIconSeq++;
      if (!state) return;
      var b = editor.querySelector('[data-focus="' + (it && findItem(it.host) ? "cardedit:" + it.host : "addcard") + '"]');
      if (b && cardDlg.returnValue !== "saved") b.focus();
    });
  }

  function openCardDialog(it) {
    if (!cardDlg || typeof cardDlg.showModal !== "function" || !state) return;
    cardItem = it;
    cardDlg.returnValue = "";
    cpart("title").textContent = it ? "Edit card" : "Add card";
    cpart("submit").textContent = it ? "Save card" : "Add card";
    cpart("delete").hidden = !it;
    var at = it ? findItem(it.host) : null;
    var hidden = !!at && at.group === null;
    cfield("title").value = it ? it.name : "";
    cfield("url").value = it ? it.url : "";
    cfield("group").value = !at ? "" : hidden ? it.group : at.group.name.trim();
    cfield("icon").value = it ? it.iconRef : "";
    cfield("description").value = it ? it.description : "";
    cfield("hidden").checked = !!hidden;
    cfield("group").placeholder = state.defaultGroup || "Services";
    var list = cpart("groups");
    list.textContent = "";
    state.groups.forEach(function (g) {
      if (g.name.trim()) list.appendChild(el("option", { value: g.name.trim() }));
    });
    cpart("icon-file").value = "";
    cardStatus("");
    cardError("");
    setCardBusy(false);
    showCardIcon();
    cardDlg.showModal();
    cfield("title").focus();
  }

  function setCardBusy(on) {
    cardBusy = on;
    ["submit", "delete", "cancel"].forEach(function (r) { cpart(r).disabled = on; });
  }

  // The preview in the dialog: an uploaded or bundled icon, else the letter.
  function showCardIcon() {
    var v = cfield("icon").value.trim();
    var src = "";
    if (/^\/icons\/[A-Za-z0-9._-]+$/.test(v) || /^https?:\/\//i.test(v)) src = v;
    else if (/^[a-z0-9][a-z0-9._-]*$/i.test(v)) src = "/static/icons/" + v.toLowerCase() + (/\.[a-z]+$/i.test(v) ? "" : ".svg");
    var slot = cpart("icon-preview");
    slot.textContent = "";
    slot.dataset.letter = initial(cfield("title").value);
    if (src) {
      var img = el("img", { src: src, alt: "", width: "36", height: "36" });
      img.addEventListener("error", function () { img.remove(); });
      slot.appendChild(img);
    }
  }

  function uploadCardIcon(file) {
    cardError("");
    if (file.size > MAX_UPLOAD) {
      cardError("That file is " + kb(file.size) + ". Images can be at most 5 MB.");
      return;
    }
    var seq = ++cardIconSeq;
    var fd = new FormData();
    fd.append("name", cfield("title").value.trim() || "card");
    fd.append("file", file);
    cardStatus("Uploading icon…");
    fetch("/api/icons", { method: "POST", body: fd, headers: { Accept: "application/json" } })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (seq !== cardIconSeq) return;
          if (r.status === 401) { setSignedIn(false); throw new Error("Your session ended. Sign in again, then try once more."); }
          if (!r.ok) throw new Error(d.error || "Upload failed (" + r.status + ").");
          cfield("icon").value = d.icon;
          showCardIcon();
          cardStatus("Icon uploaded" + (d.resized ? " and resized to " + d.width + "×" + d.height + " px." : "."));
        });
      })
      .catch(function (err) {
        if (seq !== cardIconSeq) return;
        cardStatus("");
        cardError(err instanceof TypeError ? "Couldn’t reach Outpost Hub. Check the connection and try again." : err.message);
      });
  }

  function cardRequest(method, url, body) {
    return fetch(url, {
      method: method,
      headers: body ? { "Content-Type": "application/json", Accept: "application/json" } : { Accept: "application/json" },
      body: body ? JSON.stringify(body) : undefined
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (r.ok) return d;
        if (r.status === 401) {
          setSignedIn(false);
          throw new Error("Your session ended. Close this, sign in again, and try once more.");
        }
        throw new Error(d.error || "Saving failed (" + r.status + ").");
      });
    }, function () {
      throw new Error("Couldn’t reach Outpost Hub, so nothing was saved. Check the connection and try again.");
    });
  }

  function submitCard() {
    if (cardBusy || !state) return;
    cardError("");
    var title = cfield("title").value.trim();
    var url = cfield("url").value.trim();
    if (!title) {
      cardError("Give the card a title.");
      cfield("title").focus();
      return;
    }
    if (!/^https?:\/\/[^\s/?#]+/i.test(url)) {
      cardError("The URL must start with http:// or https:// and include a host, like https://example.com.");
      cfield("url").focus();
      return;
    }
    var body = {
      title: title,
      url: url,
      group: cfield("group").value.trim(),
      icon: cfield("icon").value.trim(),
      description: cfield("description").value.trim(),
      hidden: cfield("hidden").checked,
      version: state.version
    };
    var editing = cardItem;
    if (!editing && state.tabs) body.tab = state.activeTab;
    setCardBusy(true);
    cardStatus("Saving…");
    cardRequest(editing ? "PUT" : "POST", editing ? "/api/cards/" + encodeURIComponent(editing.id) : "/api/cards", body)
      .then(function (d) {
        if (!state) return;
        state.version = d.version;
        cardsSaved = true;
        placeCard(d.card, editing);
        cardDlg.close("saved");
        render("cardedit:" + d.card.host);
        showNotice(editing ? "“" + d.card.name + "” saved." : "“" + d.card.name + "” added" + (d.card.hidden ? " as a hidden card." : "."));
      })
      .catch(function (err) {
        cardStatus("");
        cardError(err.message);
      })
      .then(function () { setCardBusy(false); });
  }

  function deleteCard() {
    var it = cardItem;
    if (!it || cardBusy || !state) return;
    if (!window.confirm("Delete “" + it.name + "”? This can’t be undone.")) return;
    setCardBusy(true);
    cardStatus("Deleting…");
    cardRequest("DELETE", "/api/cards/" + encodeURIComponent(it.id) + "?version=" + encodeURIComponent(state.version))
      .then(function (d) {
        state.version = d.version;
        cardsSaved = true;
        var at = findItem(it.host);
        if (at) at.list.splice(at.index, 1);
        cardDlg.close("saved");
        render("addcard");
        showNotice("“" + it.name + "” deleted.");
      })
      .catch(function (err) {
        cardStatus("");
        cardError(err.message);
      })
      .then(function () { setCardBusy(false); });
  }

  // Puts the saved card c into the working copy: in place when its group
  // and visibility didn't change, else last in its group (or hidden).
  function placeCard(c, old) {
    var it = item(c);
    it.icon = c.icon || "";
    if (old && old.tab !== old.origTab) it.tab = old.tab; // an unsaved move to another tab
    var at = old ? findItem(old.host) : null;
    var target = null;
    if (!c.hidden) {
      for (var i = 0; i < state.groups.length; i++) {
        if (state.groups[i].name.trim() === c.group) { target = state.groups[i]; break; }
      }
      if (!target) {
        target = { id: nextGroupId++, orig: null, name: c.group, items: [] };
        state.groups.push(target);
      }
    }
    if (at && at.group === target) {
      at.list[at.index] = it;
      return;
    }
    if (at) at.list.splice(at.index, 1);
    if (target) target.items.push(it);
    else {
      state.hidden.push(it);
      state.showHidden = true;
    }
  }

  // A short confirmation in the edit bar (role=alert box, not an error).
  function showNotice(msg) {
    showError("");
    errBox.textContent = msg;
    errBox.hidden = false;
    errBox.classList.add("is-notice");
    bar.hidden = false;
    clearTimeout(showNotice.t);
    showNotice.t = setTimeout(function () {
      if (errBox.classList.contains("is-notice")) { errBox.hidden = true; errBox.textContent = ""; }
      errBox.classList.remove("is-notice");
    }, 4000);
  }

  // ---- icon upload dialog ----

  var MAX_UPLOAD = 5 * 1024 * 1024;
  var dlg, dlgItem = null, dlgPending = null, dlgSeq = 0;

  function allItems() {
    var out = state.hidden.slice();
    state.groups.forEach(function (g) { out = out.concat(g.items); });
    return out;
  }

  function changedNames() {
    var out = {};
    allItems().forEach(function (it) {
      var n = it.name.trim();
      if (n !== it.origName) out[it.host] = n; // "" = name from the hostname
    });
    return out;
  }

  // ---- sign-in, sign-out and the Admin panel ----

  function signedIn() { return document.body.dataset.signedIn === "true"; }

  function setSignedIn(on) {
    document.body.dataset.signedIn = on ? "true" : "false";
    updateAuthUI();
  }

  function updateAuthUI() {
    if (!adminBtn) return;
    var on = signedIn();
    adminBtn.hidden = !on;
    signoutBtn.hidden = !on || !!state; // while editing, sign out from the Admin panel
  }

  function dialogPart(d, role) { return d.querySelector('[data-role="' + role + '"]'); }

  function modalError(d, msg) {
    var box = dialogPart(d, "error");
    box.textContent = msg;
    box.hidden = !msg;
  }

  function setupSignIn() {
    signinDlg = document.getElementById("signin-dialog");
    var form = dialogPart(signinDlg, "form");
    var pw = form.elements.password;
    dialogPart(signinDlg, "cancel").addEventListener("click", function () { signinDlg.close(); });
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      if (!pw.value) {
        modalError(signinDlg, "Enter the password.");
        pw.focus();
        return;
      }
      var submit = dialogPart(signinDlg, "submit");
      submit.disabled = true;
      modalError(signinDlg, "");
      fetch("/api/auth/login", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ password: pw.value })
      })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t sign in (" + r.status + ").");
            pw.value = "";
            setSignedIn(true);
            var next = afterSignIn;
            afterSignIn = null;
            signinDlg.close();
            if (next) next();
          });
        })
        .catch(function (err) {
          modalError(signinDlg, err instanceof TypeError ? "Couldn’t reach Outpost Hub. Try again." : err.message);
          pw.select();
        })
        .then(function () { submit.disabled = false; });
    });
    signinDlg.addEventListener("close", function () {
      pw.value = "";
      if (afterSignIn) { afterSignIn = null; startBtn.focus(); }
    });
  }

  function openSignIn(next) {
    if (setupRequired()) { openSetup(next); return; }
    var configured = document.body.dataset.authConfigured === "true";
    afterSignIn = next;
    dialogPart(signinDlg, "ready").hidden = !configured;
    dialogPart(signinDlg, "locked").hidden = configured;
    dialogPart(signinDlg, "submit").hidden = !configured;
    dialogPart(signinDlg, "cancel").textContent = configured ? "Cancel" : "Close";
    modalError(signinDlg, "");
    signinDlg.showModal();
    if (configured) dialogPart(signinDlg, "form").elements.password.focus();
  }

  // ---- first-run setup: create the admin password ----

  function setupRequired() { return document.body.dataset.setupRequired === "true"; }

  function checkNewPassword(pw, again) {
    if (pw.length < 8) return "Use at least 8 characters.";
    if (pw !== again) return "The two passwords don’t match.";
    return "";
  }

  function setupFirstRun() {
    setupDlg = document.getElementById("setup-dialog");
    if (!setupDlg) return;
    var form = dialogPart(setupDlg, "form");
    var pw = form.elements.password, again = form.elements.confirm;
    dialogPart(setupDlg, "cancel").addEventListener("click", function () { setupDlg.close(); });
    setupDlg.addEventListener("close", function () {
      pw.value = "";
      again.value = "";
      afterSignIn = null;
    });
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var problem = checkNewPassword(pw.value, again.value);
      modalError(setupDlg, problem);
      if (problem) { (pw.value.length < 8 ? pw : again).focus(); return; }
      var submit = dialogPart(setupDlg, "submit");
      submit.disabled = true;
      fetch("/api/auth/setup", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ password: pw.value })
      })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (r.status === 409) {
              // Someone else finished setup first: sign in instead.
              document.body.dataset.setupRequired = "false";
              document.body.dataset.authConfigured = "true";
              var next = afterSignIn;
              setupDlg.close();
              openSignIn(next);
              modalError(signinDlg, d.error || "An admin password has already been set. Sign in instead.");
              return;
            }
            if (!r.ok) throw new Error(d.error || "Couldn’t save the password (" + r.status + ").");
            document.body.dataset.setupRequired = "false";
            document.body.dataset.authConfigured = "true";
            var after = afterSignIn;
            setupDlg.close();
            setSignedIn(!!d.signed_in);
            if (after && d.signed_in) after();
            else if (d.signed_in) adminBtn.focus();
          });
        })
        .catch(function (err) {
          modalError(setupDlg, err instanceof TypeError ? "Couldn’t reach Outpost Hub. Try again." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });
  }

  function openSetup(next) {
    if (!setupDlg) return;
    modalError(setupDlg, "");
    setupDlg.showModal();
    afterSignIn = next; // after showModal: closing an open dialog clears it
    dialogPart(setupDlg, "form").elements.password.focus();
  }

  // ---- Caddy connection (Admin panel, General) ----

  var caddy = null; // { saved, edited, seq, check } once set up
  // A change the dashboard behind the panel doesn't show yet (a new Caddy
  // endpoint, Rive animations on or off): reload when it closes.
  var reloadOnClose = false;

  function setupCaddy() {
    var form = dialogPart(adminDlg, "caddy-form");
    if (!form) return;
    var input = form.elements.caddy_admin_url;
    var testBtn = dialogPart(adminDlg, "caddy-test");
    var saveBtn2 = dialogPart(adminDlg, "caddy-submit");
    var box = dialogPart(adminDlg, "caddy-status");
    caddy = { saved: null, edited: false, seq: 0 };

    function show(state, pill, detail) {
      box.dataset.state = state;
      dialogPart(adminDlg, "caddy-pill").textContent = pill;
      dialogPart(adminDlg, "caddy-detail").textContent = detail || "";
    }
    function busy(on) { testBtn.disabled = on; saveBtn2.disabled = on; }
    function when(st) {
      var d = st.checked_at ? new Date(st.checked_at) : null;
      return d && !isNaN(d) && d.getFullYear() > 1 ? " Checked at " + d.toLocaleTimeString() + "." : "";
    }
    function showStatus(st, note) {
      if (st.connected) {
        var n = st.discovered_count;
        show("connected", "Connected • " + n + (n === 1 ? " service" : " services") + " discovered",
          (note ? note + " " : "") + "Via " + st.endpoint + "." + when(st));
      } else {
        show("disconnected", "Not connected",
          (note ? note + " " : "") + (st.error || "Unknown error.") + when(st));
      }
    }
    // Responses can arrive out of order; only the latest one counts.
    function request(url, opts, onDone) {
      var my = ++caddy.seq;
      busy(true);
      showBox("caddy-error", "");
      show("checking", "Checking…", "");
      return fetch(url, opts)
        .then(function (r) {
          if (r.status === 401) { reauth(); return null; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t check the connection (" + r.status + ").");
            return d;
          });
        })
        .then(function (d) { if (d && my === caddy.seq) onDone(d); })
        .catch(function (err) {
          if (my !== caddy.seq) return;
          show("unknown", "Not checked", "");
          showBox("caddy-error", err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message);
        })
        .then(function () { if (my === caddy.seq) busy(false); });
    }

    caddy.check = function () {
      request("/api/admin/caddy/status", { headers: { Accept: "application/json" }, cache: "no-store" }, function (st) {
        caddy.saved = st.endpoint || "";
        if (!caddy.edited) input.value = caddy.saved;
        showStatus(st);
      });
    };

    input.addEventListener("input", function () { caddy.edited = true; showBox("caddy-error", ""); });

    testBtn.addEventListener("click", function () {
      var addr = input.value.trim();
      if (!addr) { showBox("caddy-error", "Enter an address to test."); input.focus(); return; }
      request("/api/admin/caddy/test", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ caddy_admin_url: addr })
      }, function (st) {
        showStatus(st, st.endpoint !== caddy.saved ? "Tested, not saved yet." : "");
      });
    });

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var addr = input.value.trim();
      if (!addr) { showBox("caddy-error", "Enter the Caddy admin endpoint."); input.focus(); return; }
      request("/api/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ caddy_admin_url: addr })
      }, function (d) {
        var changed = d.caddy_admin_url !== caddy.saved;
        caddy.saved = d.caddy_admin_url;
        caddy.edited = false;
        input.value = d.caddy_admin_url;
        if (changed) reloadOnClose = true;
        if (state && state.version === d.previous_version) state.version = d.version;
        showStatus(d.caddy, changed ? "Saved. The dashboard refreshes when you close this panel." : "Saved.");
      });
    });

    adminDlg.addEventListener("close", function () {
      caddy.seq++; // ignore answers that arrive after closing
      busy(false);
      caddy.edited = false;
      showBox("caddy-error", "");
    });
  }

  // ---- Theme tab (Admin panel) ----
  //
  // The main theme is a CSS file (themes/<slug>/theme.css, linked as
  // #theme-css), previewed as soon as it's picked and never dependent on
  // Rive. Snow follows the theme unless turned on or off here. Rive
  // animations have their own global switch; the Rive theme only matters
  // while it's on.

  var riveEnabled = false; // the saved global Rive switch
  var themeTab = null;     // { load: fn } once set up

  function setupTheme() {
    var form = dialogPart(adminDlg, "theme-form");
    if (!form) return;
    var list = form.querySelector('[data-role="theme-list"]');
    var snowSel = form.elements.snow_enabled;
    var box = form.elements.enable_rive;
    var select = form.elements.rive_theme;
    var loopSel = form.elements.rive_loop;
    var dependent = dialogPart(adminDlg, "rive-dependent");
    var submit = form.querySelector('[data-role="submit"]');
    var status = form.querySelector('[data-role="status"]');
    var error = form.querySelector('[data-role="error"]');
    var root = document.documentElement;
    var themes = {}; // slug -> theme info from /api/themes
    var saved = { theme: list.dataset.current || "default", snow: snowSel.value, rive: box.checked, pack: select.value, loop: loopSel ? loopSel.value : "" };
    var initialHref = themeLink() ? themeLink().getAttribute("href") : "";
    var savedHref = initialHref;
    var showingSnow = document.body.dataset.snow === "on"; // what this page loaded with
    riveEnabled = saved.rive;

    function themeLink() { return document.getElementById("theme-css"); }
    function radios() { return Array.prototype.slice.call(list.querySelectorAll('input[name="theme"]')); }
    function current() {
      var r = radios().filter(function (x) { return x.checked; })[0];
      return r ? r.value : saved.theme;
    }
    function say(msg) { status.textContent = msg; }
    function fail(msg) { error.textContent = msg; error.hidden = !msg; }
    // The Rive theme only applies while Rive is on: dim and disable it.
    function syncRive() {
      dependent.classList.toggle("is-off", !box.checked);
      select.disabled = !box.checked;
      if (loopSel) loopSel.disabled = !box.checked;
    }
    // Swap the theme stylesheet: a live preview that only this browser sees.
    function preview(href, slug) {
      var link = themeLink();
      if (!href) { if (link) link.remove(); }
      else {
        if (!link) {
          link = document.createElement("link");
          link.rel = "stylesheet";
          link.id = "theme-css";
          document.head.appendChild(link);
        }
        if (link.getAttribute("href") !== href) link.setAttribute("href", href);
      }
      root.dataset.themeSlug = slug;
    }
    function hrefFor(slug) { return themes[slug] ? themes[slug].url : savedHref; }
    // "Theme default (…)" names what the selected theme does.
    function syncLoopLabel() {
      var opt = loopSel && loopSel.querySelector('[data-role="rive-loop-theme"]');
      var t = themes[current()];
      if (!opt || !t) return;
      var mode = t.rive_loop || "visible";
      var other = loopSel.querySelector('option[value="' + mode + '"]');
      opt.textContent = "Theme default (" + (other ? other.textContent : mode) + ")";
    }
    function snowFor(slug, sel) {
      if (sel === "on") return true;
      if (sel === "off") return false;
      return !!(themes[slug] && themes[slug].snow);
    }
    function reset() {
      radios().forEach(function (r) { r.checked = r.value === saved.theme; });
      snowSel.value = saved.snow;
      box.checked = saved.rive;
      select.value = saved.pack;
      if (loopSel) loopSel.value = saved.loop;
      preview(savedHref, saved.theme);
      syncLoopLabel();
      syncRive();
    }

    function render(data) {
      themes = {};
      list.textContent = "";
      (data.themes || []).forEach(function (t) {
        themes[t.slug] = t;
        var label = document.createElement("label");
        label.className = "theme-option";
        var input = document.createElement("input");
        input.type = "radio";
        input.name = "theme";
        input.value = t.slug;
        var sw = document.createElement("span");
        sw.className = "theme-swatch";
        sw.setAttribute("aria-hidden", "true");
        (t.swatch && t.swatch.length ? t.swatch : []).forEach(function (c) {
          var s = document.createElement("span");
          s.style.background = c; // CSSOM, so it's allowed by the page's CSP
          sw.appendChild(s);
        });
        var text = document.createElement("span");
        text.className = "theme-text";
        var name = document.createElement("span");
        name.className = "theme-name";
        name.textContent = t.name || t.slug;
        text.appendChild(name);
        if (!t.builtin) {
          var tag = document.createElement("span");
          tag.className = "tag";
          tag.textContent = "Custom";
          name.appendChild(document.createTextNode(" "));
          name.appendChild(tag);
        }
        if (t.description) {
          var desc = document.createElement("span");
          desc.className = "theme-desc";
          desc.textContent = t.description;
          text.appendChild(desc);
        }
        label.appendChild(input);
        if (sw.childNodes.length) label.appendChild(sw);
        label.appendChild(text);
        list.appendChild(label);
      });
      saved.theme = data.active || saved.theme;
      if (themes[saved.theme]) savedHref = themes[saved.theme].url;
      var folder = dialogPart(adminDlg, "themes-folder");
      if (folder && data.folder) folder.textContent = data.folder;
      var max = dialogPart(adminDlg, "max-size");
      if (max && data.max_size) max.textContent = Math.round(data.max_size / 1048576) + " MB";
    }

    // load fetches the installed themes; keep picks the theme to select
    // (a just-uploaded one) instead of the saved one.
    function load(keep) {
      return fetch("/api/themes", { headers: { Accept: "application/json" } })
        .then(function (r) {
          if (r.status === 401) { reauth(); return; }
          if (!r.ok) throw new Error("Couldn’t load the themes (" + r.status + ").");
          return r.json().then(function (d) {
            var pick = keep || current();
            render(d);
            radios().forEach(function (r) { r.checked = r.value === (themes[pick] ? pick : saved.theme); });
            preview(hrefFor(current()), current());
            syncLoopLabel();
          });
        })
        .catch(function (err) {
          fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub to list the themes." : err.message);
        });
    }
    themeTab = { load: load };

    list.addEventListener("change", function (e) {
      if (!e.target || e.target.name !== "theme") return;
      preview(hrefFor(current()), current()); // Cancel/close without saving reverts it
      syncLoopLabel();
      say(current() !== saved.theme ? "Previewing. Save to make it everyone’s." : "");
      fail("");
    });
    snowSel.addEventListener("change", function () { say(""); fail(""); });
    box.addEventListener("change", function () { syncRive(); say(""); fail(""); });
    select.addEventListener("change", function () { say(""); fail(""); });
    if (loopSel) loopSel.addEventListener("change", function () { say(""); fail(""); });
    syncRive();

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var snow = snowSel.value === "on" ? true : snowSel.value === "off" ? false : null;
      var body = { theme: current(), snow_enabled: snow, enable_rive: box.checked };
      if (box.checked) {
        body.rive_theme = select.value;
        if (loopSel) body.rive_loop = loopSel.value;
      }
      submit.disabled = true;
      fail("");
      say("Saving…");
      fetch("/api/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify(body)
      })
        .then(function (r) {
          if (r.status === 401) { say(""); reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t save (" + r.status + ").");
            var riveChanged = !!d.enable_rive !== saved.rive || (d.enable_rive && (d.rive_theme !== saved.pack || (d.rive_loop || "") !== saved.loop));
            var snowChanged = !!d.snow !== showingSnow;
            saved = {
              theme: d.theme,
              snow: d.snow_enabled === true ? "on" : d.snow_enabled === false ? "off" : "theme",
              rive: !!d.enable_rive,
              pack: d.rive_theme,
              loop: d.rive_loop || ""
            };
            savedHref = hrefFor(d.theme);
            riveEnabled = saved.rive;
            reset();
            if (riveChanged || snowChanged) reloadOnClose = true;
            if (state && state.version === d.previous_version) state.version = d.version;
            say("Saved. " + (riveChanged || snowChanged
              ? (state ? "Animations and snow change when the page reloads." : "Animations and snow update when you close this panel.")
              : "The theme is live for everyone."));
          });
        })
        .catch(function (err) {
          say("");
          fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was saved." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });

    adminDlg.addEventListener("close", function () {
      reset(); // drop an unsaved preview
      say("");
      fail("");
    });

    setupThemeUpload(function (slug) {
      return load(slug).then(function () {
        if (current() === slug) say("Previewing the new theme. Save to make it everyone’s.");
      });
    });
  }

  function setupThemeUpload(installed) {
    var form = dialogPart(adminDlg, "theme-upload");
    if (!form) return;
    var file = form.querySelector('[data-role="theme-file"]');
    var submit = form.querySelector('[data-role="submit"]');
    var status = form.querySelector('[data-role="status"]');
    var error = form.querySelector('[data-role="error"]');
    function say(msg) { status.textContent = msg; }
    function fail(msg) { error.textContent = msg; error.hidden = !msg; }
    function clear() { form.reset(); say(""); fail(""); }
    adminDlg.addEventListener("close", clear);
    file.addEventListener("change", function () { say(""); fail(""); });

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var f = file.files && file.files[0];
      if (!f) { fail("Choose a .css or .zip file first."); return; }
      if (!/\.(css|zip)$/i.test(f.name)) { fail("Choose a .css file, or a .zip of a theme folder."); return; }
      var slug = form.elements.slug.value.trim();
      if (slug && !/^[a-z0-9_-]{1,40}$/.test(slug)) {
        fail("Folder names use lowercase letters, numbers, - and _ (up to 40).");
        return;
      }
      var fd = new FormData();
      fd.append("file", f, f.name);
      if (slug) fd.append("slug", slug);
      var name = form.elements.name.value.trim();
      if (name) fd.append("name", name);
      submit.disabled = true;
      fail("");
      say("Uploading…");
      fetch("/api/themes", { method: "POST", headers: { Accept: "application/json" }, body: fd })
        .then(function (r) {
          if (r.status === 401) { say(""); reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t upload the theme (" + r.status + ").");
            var t = d.theme || {};
            form.reset();
            say((d.replaced ? "Replaced “" : "Added “") + (t.name || t.slug) + "”.");
            return installed(t.slug);
          });
        })
        .catch(function (err) {
          say("");
          fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so the theme wasn’t uploaded." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });
  }

  // ---- Add-ons tab (Admin panel) ----
  //
  // Header extras next to the title. Saving turns them on or off for
  // everyone; the dashboard shows the change when the panel closes.

  var addonsTab = null; // { load: fn } once set up

  function setupAddons() {
    var form = dialogPart(adminDlg, "addons-form");
    if (!form) return;
    var clock = form.elements.clock_enabled;
    var format = form.elements.clock_format;
    var options = form.querySelector('[data-role="clock-options"]');
    var dtOn = form.elements.donetick_enabled;
    var dtURL = form.elements.donetick_url;
    var dtToken = form.elements.donetick_token;
    var dtOptions = form.querySelector('[data-role="donetick-options"]');
    var dtClear = form.querySelector('[data-role="donetick-clear"]');
    var dtCheck = form.querySelector('[data-role="donetick-check"]');
    var calSection = form.querySelector('[data-role="calendar-section"]');
    var calOn = form.elements.calendar_sync_enabled;
    var calURL = form.elements.calendar_url;
    var calKey = form.elements.calendar_api_key;
    var calOptions = form.querySelector('[data-role="calendar-options"]');
    var calClear = form.querySelector('[data-role="calendar-clear"]');
    var calCheck = form.querySelector('[data-role="calendar-check"]');
    var ldOn = form.elements.linkding_enabled;
    var ldName = form.elements.linkding_name;
    var ldURL = form.elements.linkding_url;
    var ldToken = form.elements.linkding_token;
    var ldOptions = form.querySelector('[data-role="linkding-options"]');
    var ldClear = form.querySelector('[data-role="linkding-clear"]');
    var ldCheck = form.querySelector('[data-role="linkding-check"]');
    var submit = form.querySelector('[data-role="submit"]');
    var status = form.querySelector('[data-role="status"]');
    var error = form.querySelector('[data-role="error"]');
    // What the page was rendered with, and what's saved now.
    var shown = { clock: clock.checked, format: format.value };
    // Donetick's settings come from GET /api/addons (they're not in the
    // page markup, which everyone can see).
    var saved = { clock: clock.checked, format: format.value, dtOn: false, dtURL: "", dtTokenSet: false,
      calOn: false, calURL: "", calKeySet: false, ldOn: false, ldName: "Linkding", ldURL: "", ldTokenSet: false };

    function say(msg) { status.textContent = msg; }
    function fail(msg) { error.textContent = msg; error.hidden = !msg; }
    // The format only matters while the clock is on: dim and disable it.
    function sync() {
      options.classList.toggle("is-off", !clock.checked);
      format.disabled = !clock.checked;
      dtOptions.classList.toggle("is-off", !dtOn.checked);
      // Calendar sync lives in the Time & Date pill: only with the clock on.
      calSection.classList.toggle("is-off", !clock.checked);
      calOn.disabled = !clock.checked;
      calOptions.classList.toggle("is-off", !clock.checked || !calOn.checked);
      ldOptions.classList.toggle("is-off", !ldOn.checked);
    }
    function showLdCheck(msg, bad) {
      ldCheck.textContent = msg || "";
      ldCheck.hidden = !msg;
      ldCheck.classList.toggle("is-bad", !!bad);
    }
    function showCalCheck(msg, bad) {
      calCheck.textContent = msg || "";
      calCheck.hidden = !msg;
      calCheck.classList.toggle("is-bad", !!bad);
    }
    function showCheck(msg, bad) {
      dtCheck.textContent = msg || "";
      dtCheck.hidden = !msg;
      dtCheck.classList.toggle("is-bad", !!bad);
    }
    function reset() {
      clock.checked = saved.clock;
      format.value = saved.format;
      dtOn.checked = saved.dtOn;
      dtURL.value = saved.dtURL;
      dtToken.value = ""; // never shown again once saved
      dtToken.placeholder = saved.dtTokenSet ? "Saved — leave blank to keep it" : "Paste the API token";
      dtClear.hidden = !saved.dtTokenSet;
      calOn.checked = saved.calOn;
      calURL.value = saved.calURL;
      calKey.value = ""; // never shown again once saved
      calKey.placeholder = saved.calKeySet ? "Saved — leave blank to keep it" : "Paste the BeaconCal API key";
      calClear.hidden = !saved.calKeySet;
      ldOn.checked = saved.ldOn;
      ldName.value = saved.ldName;
      ldURL.value = saved.ldURL;
      ldToken.value = ""; // never shown again once saved
      ldToken.placeholder = saved.ldTokenSet ? "Saved — leave blank to keep it" : "Paste the Linkding API token";
      ldClear.hidden = !saved.ldTokenSet;
      sync();
    }
    function take(d) {
      saved = {
        clock: !!d.clock_enabled, format: d.clock_format || "auto",
        dtOn: !!d.donetick_enabled, dtURL: d.donetick_url || "", dtTokenSet: !!d.donetick_token_set,
        calOn: !!d.calendar_sync_enabled, calURL: d.calendar_url || "", calKeySet: !!d.calendar_api_key_set,
        ldOn: !!d.linkding_enabled, ldName: d.linkding_name || "Linkding", ldURL: d.linkding_url || "", ldTokenSet: !!d.linkding_token_set
      };
    }
    function reportCheck(c) {
      if (!c) { showCheck(""); return; }
      if (c.ok) {
        showCheck(c.tasks === 0 ? "Connected to Donetick. No open tasks right now."
          : "Connected to Donetick: " + c.tasks + " open task" + (c.tasks === 1 ? "" : "s") + ", showing the top " + c.shown + ".");
      } else {
        showCheck("Saved, but Donetick didn’t work: " + c.error + ". The dashboard leaves the tasks out until it does.", true);
      }
    }
    function reportLdCheck(c) {
      if (!c) { showLdCheck(""); return; }
      if (c.ok) {
        showLdCheck("Connected to Linkding: " + c.bookmarks + " bookmark" + (c.bookmarks === 1 ? "" : "s") + ".");
      } else {
        showLdCheck("Saved, but Linkding didn’t work: " + c.error + ". The dashboard still searches its cards.", true);
      }
    }
    function reportCalCheck(c) {
      if (!c) { showCalCheck(""); return; }
      if (c.ok) {
        showCalCheck(c.days === 0 ? "Connected to BeaconCal. No events this month."
          : "Connected to BeaconCal: events on " + c.days + " day" + (c.days === 1 ? "" : "s") + " this month.");
      } else {
        showCalCheck("Saved, but BeaconCal didn’t work: " + c.error + ". The calendar opens without event dots until it does.", true);
      }
    }
    // put saves body and refreshes the form from the answer.
    function put(body) {
      submit.disabled = true;
      fail("");
      say("Saving…");
      return fetch("/api/addons", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify(body)
      })
        .then(function (r) {
          if (r.status === 401) { say(""); reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t save (" + r.status + ").");
            var before = saved;
            take(d);
            reset();
            reportCheck(d.donetick_check);
            reportCalCheck(d.calendar_check);
            reportLdCheck(d.linkding_check);
            var clockChanged = saved.clock !== shown.clock || (saved.clock && saved.format !== shown.format);
            var dtChanged = saved.dtOn !== before.dtOn || (saved.dtOn && (saved.dtURL !== before.dtURL || "donetick_token" in body));
            var calChanged = saved.calOn !== before.calOn || (saved.calOn && (saved.calURL !== before.calURL || "calendar_api_key" in body));
            if (calChanged) clockChanged = true;
            var ldChanged = saved.ldOn !== before.ldOn || (saved.ldOn && (saved.ldURL !== before.ldURL || saved.ldName !== before.ldName || "linkding_token" in body));
            if (ldChanged) clockChanged = true;
            if (clockChanged || dtChanged) reloadOnClose = true;
            if (state && state.version === d.previous_version) state.version = d.version;
            say("Saved." + (clockChanged || dtChanged
              ? (state ? " The dashboard changes when the page reloads." : " The dashboard updates when you close this panel.")
              : ""));
          });
        })
        .catch(function (err) {
          say("");
          fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was saved." : err.message);
        })
        .then(function () { submit.disabled = false; });
    }

    addonsTab = {
      load: function () {
        return fetch("/api/addons", { headers: { Accept: "application/json" } })
          .then(function (r) {
            if (r.status === 401) { reauth(); return; }
            if (!r.ok) throw new Error("Couldn’t load the add-ons (" + r.status + ").");
            return r.json().then(function (d) { take(d); reset(); });
          })
          .catch(function (err) {
            fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub to load the add-ons." : err.message);
          });
      }
    };

    clock.addEventListener("change", function () { sync(); say(""); fail(""); });
    dtOn.addEventListener("change", function () { sync(); say(""); fail(""); showCheck(""); });
    [dtURL, dtToken].forEach(function (el) { el.addEventListener("input", function () { say(""); fail(""); }); });
    dtClear.addEventListener("click", function () {
      if (!window.confirm("Remove the saved Donetick token? The tasks stop showing until you add one again.")) return;
      put({ donetick_enabled: false, donetick_token: "" });
    });
    ldOn.addEventListener("change", function () { sync(); say(""); fail(""); showLdCheck(""); });
    [ldName, ldURL, ldToken].forEach(function (el) { el.addEventListener("input", function () { say(""); fail(""); }); });
    ldClear.addEventListener("click", function () {
      if (!window.confirm("Remove the saved Linkding token? Bookmark search turns off until you add one again.")) return;
      put({ linkding_enabled: false, linkding_token: "" });
    });
    calOn.addEventListener("change", function () { sync(); say(""); fail(""); showCalCheck(""); });
    [calURL, calKey].forEach(function (el) { el.addEventListener("input", function () { say(""); fail(""); }); });
    calClear.addEventListener("click", function () {
      if (!window.confirm("Remove the saved BeaconCal API key? The calendar turns off until you add one again.")) return;
      put({ calendar_sync_enabled: false, calendar_api_key: "" });
    });
    format.addEventListener("change", function () { say(""); fail(""); });
    sync();

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var body = { clock_enabled: clock.checked, clock_format: format.value, donetick_enabled: dtOn.checked, donetick_url: dtURL.value.trim() };
      var token = dtToken.value.trim();
      if (token) body.donetick_token = token;
      body.calendar_sync_enabled = calOn.checked;
      body.calendar_url = calURL.value.trim();
      var key = calKey.value.trim();
      if (key) body.calendar_api_key = key;
      body.linkding_enabled = ldOn.checked;
      body.linkding_name = ldName.value.trim();
      body.linkding_url = ldURL.value.trim();
      var ldTok = ldToken.value.trim();
      if (ldTok) body.linkding_token = ldTok;
      if (ldOn.checked) {
        if (!body.linkding_url) { fail("Enter Linkding’s URL to turn bookmark search on."); ldURL.focus(); return; }
        if (!/^https?:\/\//i.test(body.linkding_url)) { fail("Linkding’s URL must start with http:// or https://."); ldURL.focus(); return; }
        if (!ldTok && !saved.ldTokenSet) { fail("Paste a Linkding API token to turn bookmark search on."); ldToken.focus(); return; }
      }
      if (calOn.checked && clock.checked) {
        if (!body.calendar_url) { fail("Enter BeaconCal’s API URL to turn calendar sync on."); calURL.focus(); return; }
        if (!/^https?:\/\//i.test(body.calendar_url)) { fail("BeaconCal’s API URL must start with http:// or https://."); calURL.focus(); return; }
        if (!key && !saved.calKeySet) { fail("Paste a BeaconCal API key to turn calendar sync on."); calKey.focus(); return; }
      }
      if (dtOn.checked) {
        if (!body.donetick_url) { fail("Enter Donetick’s address to turn it on."); dtURL.focus(); return; }
        if (!/^https?:\/\//i.test(body.donetick_url)) { fail("Donetick’s address must start with http:// or https://."); dtURL.focus(); return; }
        if (!token && !saved.dtTokenSet) { fail("Paste a Donetick API token to turn it on."); dtToken.focus(); return; }
      }
      if (dtOn.checked) showCheck("Checking Donetick…");
      if (calOn.checked) showCalCheck("Checking BeaconCal…");
      if (ldOn.checked) showLdCheck("Checking Linkding…");
      put(body);
    });

    adminDlg.addEventListener("close", function () {
      reset(); // drop unsaved changes
      say("");
      fail("");
      showCheck("");
      showCalCheck("");
      showLdCheck("");
    });
  }

  // ---- change password (Admin panel, General) ----

  function setupPasswordChange() {
    var form = dialogPart(adminDlg, "pw-form");
    if (!form) return; // the password is set outside the app
    var cur = form.elements.current, pw = form.elements["new"], again = form.elements.confirm;
    var submit = dialogPart(adminDlg, "pw-submit");
    function clear() { cur.value = ""; pw.value = ""; again.value = ""; }
    adminDlg.addEventListener("close", function () {
      clear();
      showBox("pw-error", "");
      setText("pw-status", "");
    });
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      setText("pw-status", "");
      var problem = !cur.value ? "Enter your current password." : checkNewPassword(pw.value, again.value);
      showBox("pw-error", problem);
      if (problem) return;
      submit.disabled = true;
      fetch("/api/auth/password", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ current: cur.value, "new": pw.value })
      })
        .then(function (r) {
          if (r.status === 401) { reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t change the password (" + r.status + ").");
            clear();
            setText("pw-status", "Password changed. Every other browser has been signed out.");
          });
        })
        .catch(function (err) {
          showBox("pw-error", err instanceof TypeError ? "Couldn’t reach Outpost Hub, so the password wasn’t changed." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });
  }

  // ---- Admin panel: the Tabs add-on ----

  var tabsAdmin = null;

  function setupTabsAdmin() {
    var form = adminDlg.querySelector('[data-role="tabs-form"]');
    if (!form) return;
    var on = form.elements.tabs_enabled;
    var def = form.elements.default_tab;
    var listEl = form.querySelector('[data-role="tab-list"]');
    var newName = form.elements.new_tab;
    var addBtn = form.querySelector('[data-role="tab-add"]');
    var submit = form.querySelector('[data-role="submit"]');
    var status = form.querySelector('[data-role="status"]');
    var error = form.querySelector('[data-role="error"]');
    var rows = []; // {id ("" for new), name, system, cards}
    var loaded = false;

    function say(msg) { status.textContent = msg || ""; }
    function fail(msg) { error.textContent = msg || ""; error.hidden = !msg; }
    function touched() { say(""); fail(""); }

    function take(d) {
      on.checked = !!d.enabled;
      rows = (d.tabs || []).map(function (t) { return { id: t.id, name: t.name, system: !!t.system, cards: t.cards || 0 }; });
      draw(d.default_tab);
      loaded = true;
    }

    function draw(selected, focus) {
      var keep = selected || def.value;
      def.textContent = "";
      rows.forEach(function (r) {
        if (!r.id) return; // a new tab can be the default once it's saved
        var o = el("option", { value: r.id }, r.name.trim() || r.id);
        if (r.id === keep) o.selected = true;
        def.appendChild(o);
      });
      listEl.textContent = "";
      rows.forEach(function (r, i) {
        var name = el("input", { type: "text", maxlength: "40", value: r.name, spellcheck: "false", autocomplete: "off",
          "aria-label": "Name of tab " + (i + 1), "data-focus": "tname:" + i });
        name.addEventListener("input", function () {
          r.name = name.value;
          touched();
          var o = r.id && def.querySelector('option[value="' + r.id + '"]');
          if (o) o.textContent = r.name.trim() || r.id;
        });
        var info = r.system ? el("span", { class: "tag" }, "Built in")
          : !r.id ? el("span", { class: "tag" }, "New")
          : el("span", { class: "tab-cards" }, r.cards + (r.cards === 1 ? " card" : " cards"));
        var up = iconButton("↑", "Move tab “" + r.name + "” up", "tup:" + i, i === 0, function () { move(i, -1); });
        var down = iconButton("↓", "Move tab “" + r.name + "” down", "tdown:" + i, i === rows.length - 1, function () { move(i, 1); });
        var parts = [name, info, up, down];
        if (!r.system) {
          var del = el("button", { type: "button", class: "btn btn-small", "data-focus": "tdel:" + i, "aria-label": "Remove tab “" + r.name + "”" }, "Remove");
          del.addEventListener("click", function () { remove(i); });
          parts.push(del);
        }
        listEl.appendChild(el("li", { class: "tabs-admin-row" }, parts));
      });
      if (focus) {
        var f = listEl.querySelector('[data-focus="' + focus + '"]');
        if (f && !f.disabled) f.focus();
      }
    }

    function move(i, delta) {
      var to = i + delta;
      if (to < 0 || to >= rows.length) return;
      var r = rows.splice(i, 1)[0];
      rows.splice(to, 0, r);
      touched();
      var dir = delta < 0 ? "tup:" : "tdown:";
      if (to === 0) dir = "tdown:";
      if (to === rows.length - 1) dir = "tup:";
      draw(null, dir + to);
    }

    function remove(i) {
      var r = rows[i];
      if (r.id && r.cards && !window.confirm("Remove the “" + r.name + "” tab? Its " + r.cards + " card" + (r.cards === 1 ? "" : "s") +
        " move to the default tab when you save.")) return;
      rows.splice(i, 1);
      touched();
      draw(null, rows.length ? "tname:" + Math.min(i, rows.length - 1) : null);
    }

    function add() {
      var name = newName.value.trim();
      touched();
      if (!name) { fail("Type a name for the new tab."); newName.focus(); return; }
      if (rows.some(function (r) { return r.name.trim().toLowerCase() === name.toLowerCase(); })) {
        fail("There’s already a tab called “" + name + "”.");
        newName.focus();
        return;
      }
      rows.push({ id: "", name: name, system: false, cards: 0 });
      newName.value = "";
      draw(null);
      newName.focus();
      say("“" + name + "” is added when you save.");
    }

    addBtn.addEventListener("click", add);
    newName.addEventListener("keydown", function (e) {
      if (e.key === "Enter") { e.preventDefault(); add(); }
    });
    on.addEventListener("change", touched);
    def.addEventListener("change", touched);

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      if (!loaded) return;
      fail("");
      var seen = {};
      for (var i = 0; i < rows.length; i++) {
        var n = rows[i].name.trim();
        var problem = !n ? "Tab names can’t be blank."
          : seen[n.toLowerCase()] ? "There are two tabs called “" + n + "”. Rename one of them."
          : "";
        if (problem) {
          fail(problem);
          var input = listEl.querySelector('[data-focus="tname:' + i + '"]');
          if (input) input.focus();
          return;
        }
        seen[n.toLowerCase()] = true;
      }
      var body = {
        enabled: on.checked,
        default_tab: def.value,
        tabs: rows.map(function (r) { return r.id ? { id: r.id, name: r.name.trim() } : { name: r.name.trim() }; })
      };
      submit.disabled = true;
      say("Saving…");
      fetch("/api/tabs", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify(body)
      })
        .then(function (r) {
          if (r.status === 401) { say(""); reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t save the tabs (" + r.status + ").");
            take(d);
            reloadOnClose = true;
            say("Saved." + (state ? " Save or cancel your layout changes, then reload the page to see the tabs."
              : " The dashboard updates when you close this panel."));
          });
        })
        .catch(function (err) {
          say("");
          fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was saved." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });

    tabsAdmin = {
      load: function () {
        touched();
        return fetch("/api/tabs", { headers: { Accept: "application/json" }, cache: "no-store" })
          .then(function (r) {
            if (r.status === 401) { reauth(); return; }
            if (!r.ok) throw new Error("Couldn’t load the tabs (" + r.status + ").");
            return r.json().then(take);
          })
          .catch(function (err) {
            fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub to load the tabs." : err.message);
          });
      }
    };
  }

  function setupAdmin() {
    adminDlg = document.getElementById("admin-dialog");
    var form = dialogPart(adminDlg, "form");
    var input = form.elements.title;
    var titleEl = document.getElementById("site-title");
    dialogPart(adminDlg, "close").addEventListener("click", function () { adminDlg.close(); });
    dialogPart(adminDlg, "signout").addEventListener("click", signOut);
    setupAdminTabs();
    setupBackup();
    setupPasswordChange();
    setupCaddy();
    setupTheme();
    setupAddons();
    setupTabsAdmin();
    setupAdminContext();
    setupBigScreenAdmin();
    adminDlg.addEventListener("close", function () {
      // Show the change, unless an edit session is open.
      if (reloadOnClose && !state) window.location.reload();
    });
    input.addEventListener("input", function () { dialogPart(adminDlg, "status").textContent = ""; });
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var title = input.value.trim();
      modalError(adminDlg, "");
      if (!title) {
        modalError(adminDlg, "The title can’t be blank.");
        input.focus();
        return;
      }
      var submit = dialogPart(adminDlg, "submit");
      submit.disabled = true;
      dialogPart(adminDlg, "status").textContent = "Saving…";
      fetch("/api/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ title: title })
      })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (r.status === 401) {
              setSignedIn(false);
              adminDlg.close();
              openSignIn(openAdmin);
              return;
            }
            if (!r.ok) throw new Error(d.error || "Couldn’t save (" + r.status + ").");
            titleEl.textContent = d.title;
            document.title = d.title;
            input.value = d.title;
            dialogPart(adminDlg, "status").textContent = "Saved. The new title is live.";
            // Only the title changed, so an open Edit session can still save.
            if (state && state.version === d.previous_version) state.version = d.version;
          });
        })
        .catch(function (err) {
          dialogPart(adminDlg, "status").textContent = "";
          modalError(adminDlg, err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was saved." : err.message);
        })
        .then(function () { submit.disabled = false; });
    });
  }

  function openAdmin() {
    if (!signedIn()) { openSignIn(openAdmin); return; }
    var input = dialogPart(adminDlg, "form").elements.title;
    input.value = document.getElementById("site-title").textContent;
    dialogPart(adminDlg, "status").textContent = "";
    modalError(adminDlg, "");
    adminDlg.showModal();
    if (caddy) caddy.check();
    if (themeTab) themeTab.load();
    if (addonsTab) addonsTab.load();
    if (tabsAdmin) tabsAdmin.load();
    if (bigAdmin) bigAdmin.load();
    var pane = adminDlg.querySelector('[data-context-pane="' + (adminDlg.dataset.context || "main") + '"]');
    var tab = pane.querySelector('[role="tab"][aria-selected="true"]');
    if (tab && tab.id === "admin-tab-general") {
      input.focus();
      input.select();
    } else if (tab) {
      tab.focus();
    }
  }

  // ---- Admin context: Main Dashboard | Big Screen ----

  var bigAdmin = null; // { load: fn } once set up

  function setupAdminContext() {
    var buttons = Array.prototype.slice.call(adminDlg.querySelectorAll(".context-btn"));
    var badge = dialogPart(adminDlg, "context-badge");
    function show(ctx, focus) {
      adminDlg.dataset.context = ctx;
      buttons.forEach(function (b) { b.setAttribute("aria-pressed", b.dataset.context === ctx ? "true" : "false"); });
      Array.prototype.forEach.call(adminDlg.querySelectorAll("[data-context-pane]"), function (p) {
        p.hidden = p.dataset.contextPane !== ctx;
      });
      badge.textContent = ctx === "big" ? "Editing: Big Screen" : "Editing: Main Dashboard";
      if (focus) {
        var tab = adminDlg.querySelector('[data-context-pane="' + ctx + '"] [role="tab"][aria-selected="true"]');
        if (tab) tab.focus();
      }
    }
    buttons.forEach(function (b) {
      b.addEventListener("click", function () { show(b.dataset.context, false); });
    });
    show("main", false);
  }

  function setupBigScreenAdmin() {
    var form = dialogPart(adminDlg, "big-form");
    if (!form) return;
    var f = form.elements;
    var memberList = form.querySelector('[data-role="member-list"]');
    var addMember = form.querySelector('[data-role="member-add"]');
    var status = form.querySelector('[data-role="status"]');
    var error = form.querySelector('[data-role="error"]');
    var submit = form.querySelector('[data-role="submit"]');
    var dtSource = form.querySelector('[data-role="big-dt-source"]');
    var netsYou = form.querySelector('[data-role="big-nets-you"]');
    var dtClear = form.querySelector('[data-role="big-dt-clear"]');
    var dtCheck = form.querySelector('[data-role="big-dt-check"]');
    var displays = form.querySelector('[data-role="big-displays"]');
    var hookExample = form.querySelector('[data-role="big-hook-example"]');
    var hookState = form.querySelector('[data-role="big-hook-state"]');
    var hookNew = form.querySelector('[data-role="big-hook-new"]');
    var hookToken = form.querySelector('[data-role="big-hook-token"]');
    var hookGenerate = form.querySelector('[data-role="big-hook-generate"]');
    var hookClear = form.querySelector('[data-role="big-hook-clear"]');
    var clears = Array.prototype.slice.call(form.querySelectorAll('[data-role="big-clear"]'));
    var albumLoad = form.querySelector('[data-role="big-album-load"]');
    var haStatus = form.querySelector('[data-role="big-ha-status"]');
    var albumStatus = form.querySelector('[data-role="big-album-status"]');
    var albums = null; // the album list from Immich, once loaded
    var saved = null;
    var maxMembers = 12;

    // The album picker: only the chosen album's photos reach the wall.
    function setAlbums(list, chosen) {
      var sel = f.immich_album;
      sel.textContent = "";
      var none = document.createElement("option");
      none.value = "";
      none.textContent = list ? "Choose an album" : "Load the albums first";
      sel.append(none);
      var found = false;
      (list || []).forEach(function (a) {
        var o = document.createElement("option");
        o.value = a.id;
        o.textContent = a.name + " (" + a.photos + (a.photos === 1 ? " item)" : " items)");
        if (a.id === chosen) found = true;
        sel.append(o);
      });
      if (chosen && !found) {
        var keep = document.createElement("option");
        keep.value = chosen;
        keep.textContent = list ? "Saved album (not found in Immich)" : "Saved album";
        sel.append(keep);
      }
      sel.value = chosen || "";
    }

    function loadAlbums(quiet) {
      var url = f.immich_url.value.trim();
      var token = f.immich_token.value.trim();
      if (!url) { if (!quiet) albumStatus.textContent = "Type the Immich address first."; return; }
      if (!token && !(saved && saved.immich_token_set)) { if (!quiet) albumStatus.textContent = "Paste an Immich API key first."; return; }
      var chosen = f.immich_album.value;
      albumStatus.textContent = "Loading albums…";
      albumLoad.disabled = true;
      fetch("/api/big-screen/immich/albums", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ immich_url: url, immich_token: token })
      })
        .then(function (r) {
          if (r.status === 401) { reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t load the albums (" + r.status + ").");
            albums = d.albums || [];
            setAlbums(albums, chosen);
            albumStatus.textContent = albums.length
              ? "Found " + albums.length + (albums.length === 1 ? " album." : " albums.") + " Pick one, then save."
              : "Immich has no albums yet. Make one and add the photos you want on the wall.";
          });
        })
        .catch(function (err) {
          albumStatus.textContent = err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message;
        })
        .finally(function () { albumLoad.disabled = false; });
    }
    albumLoad.addEventListener("click", function () { loadAlbums(false); });

    // Where events added on the wall go: a BeaconCal calendar (the key
    // needs write access) or Outpost Hub itself (0).
    var bcalLoad = form.querySelector('[data-role="big-bcal-load"]');
    var bcalStatus = form.querySelector('[data-role="big-bcal-status"]');
    var bcalCals = null;
    function setBcalCals(list, chosen, canWrite) {
      var sel = f.beaconcal_write_calendar_id;
      chosen = Number(chosen) || 0;
      sel.textContent = "";
      var none = document.createElement("option");
      none.value = "0";
      none.textContent = "Keep them in Outpost Hub";
      sel.append(none);
      var found = false;
      (list || []).forEach(function (c) {
        var o = document.createElement("option");
        o.value = String(c.id);
        o.textContent = c.name + " (BeaconCal calendar " + c.id + ")";
        o.disabled = canWrite === false && c.id !== chosen;
        if (c.id === chosen) found = true;
        sel.append(o);
      });
      if (chosen && !found) {
        var keep = document.createElement("option");
        keep.value = String(chosen);
        keep.textContent = list ? "BeaconCal calendar " + chosen + " (not granted to this key)" : "BeaconCal calendar " + chosen;
        sel.append(keep);
      }
      sel.value = String(chosen);
    }
    function loadBcalCals() {
      var url = f.beaconcal_url.value.trim();
      var token = f.beaconcal_token.value.trim();
      if (!url) { bcalStatus.textContent = "Type the BeaconCal address first."; return; }
      if (!token && !(saved && saved.beaconcal_token_set)) { bcalStatus.textContent = "Paste a BeaconCal API key first."; return; }
      var chosen = f.beaconcal_write_calendar_id.value;
      bcalStatus.textContent = "Loading calendars…";
      bcalLoad.disabled = true;
      fetch("/api/big-screen/beaconcal/calendars", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ beaconcal_url: url, beaconcal_token: token })
      })
        .then(function (r) {
          if (r.status === 401) { reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t load the calendars (" + r.status + ").");
            bcalCals = d.calendars || [];
            var canWrite = d.access === "write";
            setBcalCals(bcalCals, chosen, canWrite);
            if (d.access === "read") bcalStatus.textContent = "This key is read-only, so events added on the wall stay in Outpost Hub. To save them to BeaconCal, give the key Read & Write access in BeaconCal (Admin → API Keys) and load again.";
            else if (d.access === "unsupported") bcalStatus.textContent = "This BeaconCal can’t accept new events yet (update it to a version with API write access), so events added on the wall stay in Outpost Hub.";
            else bcalStatus.textContent = bcalCals.length ? "The key can write. Pick the calendar for events added on the wall, then save." : "The key can write but wasn’t granted any calendars.";
          });
        })
        .catch(function (err) {
          bcalStatus.textContent = err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message;
        })
        .finally(function () { bcalLoad.disabled = false; });
    }
    bcalLoad.addEventListener("click", loadBcalCals);
    var tokens = { donetick_token: "Donetick API token", beaconcal_token: "BeaconCal API key", immich_token: "Immich API key", ha_token: "Home Assistant token", tandoor_token: "Tandoor API token" };

    function say(msg) { status.textContent = msg; if (msg) reveal(status); }
    function fail(msg) { error.textContent = msg; error.hidden = !msg; if (msg) reveal(error); }
    function showCheck(msg, bad) {
      dtCheck.textContent = msg || "";
      dtCheck.hidden = !msg;
      dtCheck.classList.toggle("is-bad", !!bad);
    }

    function memberRow(m) {
      var li = el("li", { class: "big-member" });
      li.dataset.id = m.id || "";
      var name = el("input", { type: "text", maxlength: "40", placeholder: "Name", "aria-label": "Name", autocomplete: "off", value: m.name || "" });
      // Their Donetick account: picked from the circle when it loads,
      // else typed as a user id.
      var uid = el("input", { type: "number", min: "0", step: "1", inputmode: "numeric", "aria-label": "Donetick user id for " + (m.name || "this person"), title: "Donetick user id", value: String(m.donetick_user_id || 0) });
      var acct = el("select", { "aria-label": "Donetick account for " + (m.name || "this person"), title: "Donetick account" });
      var account = el("div", { class: "big-member-account" });
      account.append(acct, uid);
      acct.dataset.k = "acct";
      acct.addEventListener("change", function () {
        li.dataset.picked = "1";
        li.classList.remove("is-guessed");
        uid.hidden = acct.value !== "other";
        if (acct.value === "other") uid.focus();
        else uid.value = acct.value;
      });
      uid.addEventListener("input", function () { li.dataset.picked = "1"; });
      var color = el("input", { type: "color", "aria-label": "Colour", title: "Colour", value: m.color || "#f0a43a" });
      var remove = el("button", { type: "button", class: "btn btn-small" }, "Remove");
      var token = el("input", { type: "password", maxlength: "512", autocomplete: "new-password", spellcheck: "false", "aria-label": "Donetick token for " + (m.name || "this person"),
        placeholder: m.donetick_token_set ? "Token saved — blank keeps it" : "Their Donetick token" });
      var pin = el("input", { type: "password", maxlength: "4", inputmode: "numeric", pattern: "[0-9]{4}", autocomplete: "new-password", "aria-label": "4-digit PIN for " + (m.name || "this person"),
        placeholder: m.pin_set ? "PIN saved" : "4-digit PIN" });
      name.addEventListener("input", function () { if (!li.dataset.picked) fillAccount(li); });
      name.dataset.k = "name"; uid.dataset.k = "uid"; color.dataset.k = "color"; token.dataset.k = "token"; pin.dataset.k = "pin";
      pin.addEventListener("input", function () { pin.value = pin.value.replace(/[^0-9]/g, "").slice(0, 4); });
      remove.addEventListener("click", function () {
        li.remove();
        syncAdd();
        addMember.focus();
      });
      var secrets = el("div", { class: "big-member-secrets" });
      secrets.append(token, pin);
      [["donetick_token", m.donetick_token_set, "Remove token"], ["pin", m.pin_set, "Remove PIN"]].forEach(function (x) {
        if (!x[1]) return;
        var b = el("button", { type: "button", class: "btn btn-small" }, x[2]);
        b.addEventListener("click", function () {
          li.dataset["drop_" + x[0]] = "1";
          b.textContent = "Removed on save";
          b.disabled = true;
          (x[0] === "pin" ? pin : token).placeholder = "Not set";
        });
        secrets.append(b);
      });
      li.append(name, account, color, remove, secrets);
      fillAccount(li);
      return li;
    }

    // The Donetick circle's accounts for the roster picker: null until
    // they load (or when they can't), and then each row types an id.
    var dtAccounts = null;
    var accountsLoad = form.querySelector('[data-role="big-dt-accounts-load"]');
    var accountsStatus = form.querySelector('[data-role="big-dt-accounts-status"]');
    function firstWord(s) { return String(s || "").trim().toLowerCase().split(/\s+/)[0] || ""; }
    // guessAccount finds the one account whose name matches the person's
    // (the whole name, or else the first word), not already someone else's.
    function guessAccount(li) {
      var name = li.querySelector('[data-k="name"]').value.trim().toLowerCase();
      if (!name || !dtAccounts) return 0;
      var taken = {};
      Array.prototype.forEach.call(memberList.children, function (o) {
        if (o !== li) taken[accountOf(o)] = true;
      });
      var free = dtAccounts.filter(function (a) { return !taken[a.id]; });
      var whole = free.filter(function (a) { return a.name.trim().toLowerCase() === name; });
      if (whole.length === 1) return whole[0].id;
      var first = free.filter(function (a) { return firstWord(a.name) === firstWord(name); });
      return first.length === 1 ? first[0].id : 0;
    }
    function accountOf(li) {
      var acct = li.querySelector('[data-k="acct"]'), uid = li.querySelector('[data-k="uid"]');
      if (!acct.hidden && acct.value !== "other") return parseInt(acct.value, 10) || 0;
      return parseInt(uid.value, 10) || 0;
    }
    function fillAccount(li) {
      var acct = li.querySelector('[data-k="acct"]'), uid = li.querySelector('[data-k="uid"]');
      var current = parseInt(uid.value, 10) || 0;
      acct.textContent = "";
      li.classList.remove("is-guessed");
      if (!dtAccounts) {
        acct.hidden = true;
        uid.hidden = false;
        return;
      }
      if (!current && !li.dataset.picked) {
        current = guessAccount(li);
        if (current) li.classList.add("is-guessed");
      }
      var opt = function (v, text) {
        var o = document.createElement("option");
        o.value = String(v);
        o.textContent = text;
        acct.append(o);
      };
      opt(0, "No Donetick account");
      var known = current === 0;
      dtAccounts.forEach(function (a) {
        opt(a.id, (a.name || "Donetick user") + " (#" + a.id + ")");
        if (a.id === current) known = true;
      });
      if (!known) opt(current, "Donetick user #" + current + " (not in the circle)");
      opt("other", "Type an id…");
      acct.value = String(current);
      uid.value = String(current);
      acct.title = li.classList.contains("is-guessed") ? "Picked by name: check it’s right" : "Donetick account";
      acct.hidden = false;
      uid.hidden = true;
    }
    function loadAccounts(quiet) {
      var url = f.donetick_url.value.trim(), token = f.donetick_token.value.trim();
      accountsStatus.textContent = "Loading Donetick accounts…";
      accountsLoad.disabled = true;
      return fetch("/api/big-screen/donetick/members", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify({ donetick_url: url, donetick_token: token })
      })
        .then(function (r) {
          if (r.status === 401) { reauth(); return; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "Couldn’t load the Donetick accounts (" + r.status + ").");
            dtAccounts = (d.members || []).filter(function (a) { return a.id > 0; });
            Array.prototype.forEach.call(memberList.children, fillAccount);
            var guessed = memberList.querySelectorAll(".is-guessed").length;
            accountsStatus.textContent = dtAccounts.length + " Donetick account" + (dtAccounts.length === 1 ? "" : "s") + " in the circle." +
              (guessed ? " " + guessed + " picked by matching names (highlighted): check them, then save." : "");
          });
        })
        .catch(function (err) {
          dtAccounts = null;
          Array.prototype.forEach.call(memberList.children, fillAccount);
          var msg = err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message;
          accountsStatus.textContent = quiet && /address first|token first/.test(msg) ? "Connect Donetick (Donetick tab) to pick each person’s account from a list." : msg;
        })
        .finally(function () { accountsLoad.disabled = false; });
    }
    accountsLoad.addEventListener("click", function () { loadAccounts(false); });
    function syncAdd() { addMember.disabled = memberList.children.length >= maxMembers; }
    function members() {
      return Array.prototype.map.call(memberList.children, function (li) {
        var q = function (k) { return li.querySelector('[data-k="' + k + '"]'); };
        var m = { id: li.dataset.id, name: q("name").value.trim(), donetick_user_id: accountOf(li), color: q("color").value };
        // Secrets go only when typed ("" removes one); otherwise the saved one stays.
        var tok = q("token").value.trim(), pin = q("pin").value;
        if (tok) m.donetick_token = tok; else if (li.dataset.drop_donetick_token) m.donetick_token = "";
        if (pin) m.pin = pin; else if (li.dataset.drop_pin) m.pin = "";
        return m;
      });
    }

    // ---- The front page ----
    var FRONT_DAYS = ["sun", "mon", "tue", "wed", "thu", "fri", "sat"];
    var today = "";
    var wxFind = form.querySelector('[data-role="big-wx-find"]');
    var wxPick = form.querySelector('[data-role="big-wx-pick"]');
    var wxPickWrap = form.querySelector('[data-role="big-wx-pick-wrap"]');
    var wxStatus = form.querySelector('[data-role="big-wx-status"]');
    var countPinned = form.querySelector('[data-role="big-count-pinned"]');
    var wxPlaces = [];
    function syncCountdown() { countPinned.hidden = f.countdown_mode.value !== "pinned"; }
    f.countdown_mode.addEventListener("change", syncCountdown);
    form.querySelector('[data-role="big-supper-tonight"]').addEventListener("click", function () {
      var d = new Date();
      f.supper_override_date.value = today || (d.getFullYear() + "-" + String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0"));
      f.supper_override_text.focus();
    });
    // Tandoor: the cache's state, and Force Pull.
    var tdPull = form.querySelector('[data-role="big-tandoor-pull"]');
    var tdStatus = form.querySelector('[data-role="big-tandoor-status"]');
    function tdSay(msg, bad) {
      tdStatus.textContent = msg || "";
      tdStatus.classList.toggle("is-bad", !!bad);
    }
    function showTandoor(d) {
      var st = d.tandoor || {};
      if (!d.tandoor_url || !d.tandoor_token_set) { tdSay(""); return; }
      if (st.error) { tdSay("Last pull failed: " + st.error, true); return; }
      if (!st.date) { tdSay("Not pulled yet: it pulls within a few minutes, or tap Force Pull."); return; }
      var when = st.today ? "today" : st.date;
      if (!st.supper) { tdSay("Pulled " + when + ": no meal planned in Tandoor."); return; }
      var rs = st.recipes || [];
      tdSay("Pulled " + when + ": " + st.supper + (rs.length ? " (" + rs.length + (rs.length === 1 ? " recipe" : " recipes") + " with ingredients and steps)" : " (no recipe linked)") + ".");
    }
    tdPull.addEventListener("click", function () {
      var dirty = saved && (f.tandoor_url.value.trim() !== (saved.tandoor_url || "") || f.tandoor_token.value.trim() !== "" ||
        f.tandoor_meal_type.value.trim() !== (saved.tandoor_meal_type || ""));
      if (dirty) { tdSay("Save the Tandoor settings first, then Force Pull.", true); return; }
      if (!saved || !saved.tandoor_url || !saved.tandoor_token_set) { tdSay("Enter Tandoor’s address and an API token, and save.", true); f.tandoor_url.focus(); return; }
      tdPull.disabled = true;
      tdSay("Pulling today’s supper from Tandoor…");
      fetch("/api/big-screen/tandoor/pull", {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: "{}"
      })
        .then(function (r) {
          if (r.status === 401) { tdSay(""); reauth(); return null; }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "The pull didn’t work (" + r.status + ").");
            return d;
          });
        })
        .then(function (d) {
          if (!d) return;
          if (saved) saved.tandoor = d.tandoor;
          tdSay(d.message + (d.warning ? " " + d.warning : ""), !!d.warning);
        })
        .catch(function (err) {
          tdSay(err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message, true);
        })
        .finally(function () { tdPull.disabled = false; });
    });
    function usePlace(p) {
      f.weather_location.value = p.label;
      f.weather_lat.value = String(p.lat);
      f.weather_lon.value = String(p.lon);
      wxStatus.textContent = "Save Big Screen to use " + p.label + ".";
    }
    wxFind.addEventListener("click", function () {
      var q = f.weather_location.value.trim();
      if (!q) { wxStatus.textContent = "Type a town or city first."; f.weather_location.focus(); return; }
      wxStatus.textContent = "Looking it up…";
      wxFind.disabled = true;
      fetch("/api/big-screen/weather/places?q=" + encodeURIComponent(q), { headers: { Accept: "application/json" } })
        .then(function (r) {
          if (r.status === 401) { reauth(); throw new Error(""); }
          return r.json().catch(function () { return {}; }).then(function (d) {
            if (!r.ok) throw new Error(d.error || "The lookup didn’t work (" + r.status + ").");
            return d;
          });
        })
        .then(function (d) {
          wxPlaces = d.places || [];
          wxPick.textContent = "";
          if (!wxPlaces.length) { wxPickWrap.hidden = true; wxStatus.textContent = "No place found by that name."; return; }
          wxPlaces.forEach(function (p, i) {
            var o = document.createElement("option");
            o.value = String(i);
            o.textContent = p.label;
            wxPick.append(o);
          });
          wxPickWrap.hidden = wxPlaces.length < 2;
          usePlace(wxPlaces[0]);
        })
        .catch(function (err) { if (err.message) wxStatus.textContent = err.message; })
        .finally(function () { wxFind.disabled = false; });
    });
    wxPick.addEventListener("change", function () { var p = wxPlaces[parseInt(wxPick.value, 10)]; if (p) usePlace(p); });

    function hookText(set) {
      var origin = window.location.origin;
      hookExample.textContent = "curl -X POST " + origin + "/api/big-screen/voice/webhook \\\n" +
        "  -H 'Authorization: Bearer " + (set ? "<your token>" : "<generate a token first>") + "' \\\n" +
        "  -H 'Content-Type: application/json' \\\n" +
        "  -d '{\"action\":\"start_timer\",\"seconds\":300,\"label\":\"Pasta\"}'\n\n" +
        "Actions: start_timer, cancel_timer, announce (text, seconds), refresh (target: tasks|calendar|map|front|page), voice_state (state),\n" +
        "tonight_supper (text; \"\" clears it)";
      hookState.textContent = set ? "A webhook token is saved. Generating a new one replaces it." : "No token yet, so the webhook is off.";
      hookGenerate.textContent = set ? "Generate a new token" : "Generate token";
      hookClear.hidden = !set;
    }

    function reset() {
      if (!saved) return;
      var d = saved;
      maxMembers = d.max_members || 12;
      f.enabled.checked = !!d.enabled;
      f.title.value = d.title || "";
      f.title.placeholder = d.default_title || "Family Hub";
      ["show_calendar", "show_timers", "show_note", "show_photos", "show_map", "show_unassigned"].forEach(function (k) { f[k].checked = !!d[k]; });
      memberList.textContent = "";
      (d.members || []).forEach(function (m) { memberList.append(memberRow(m)); });
      syncAdd();
      f.donetick_url.value = d.donetick_url || "";
      f.voice_ws_url.value = d.voice_ws_url || "";
      f.ai_endpoint_url.value = d.ai_endpoint_url || "";
      f.beaconcal_url.value = d.beaconcal_url || "";
      f.beaconcal_calendar_id.value = d.beaconcal_calendar_id || "";
      setBcalCals(bcalCals, d.beaconcal_write_calendar_id || 0);
      if (!d.beaconcal_check) bcalStatus.textContent = "";
      f.immich_url.value = d.immich_url || "";
      f.ha_url.value = d.ha_url || "";
      setAlbums(albums, d.immich_album || "");
      albumStatus.textContent = "";
      f.map_mode.value = d.map_mode || "floorplan";
      f.map_config_json.value = d.map_config_json || "";
      f.wall_nets.value = d.wall_nets || "";
      f.newspaper_minutes.value = String(d.newspaper_minutes == null ? 10 : d.newspaper_minutes);
      // The front page.
      f.masthead_title.value = d.masthead_title || "";
      f.masthead_title.placeholder = d.default_masthead_title || "THE DAILY DASHBOARD";
      f.voice_button_label.value = d.voice_button_label || "";
      f.voice_button_label.placeholder = d.default_voice_label || "Talk to AI";
      FRONT_DAYS.forEach(function (day) { f["supper_" + day].value = (d.supper_week || {})[day] || ""; });
      f.supper_override_text.value = d.supper_override_text || "";
      f.tandoor_url.value = d.tandoor_url || "";
      f.tandoor_meal_type.value = d.tandoor_meal_type || "";
      f.tandoor_meal_type.placeholder = d.default_tandoor_meal || "Dinner";
      showTandoor(d);
      f.supper_override_date.value = d.supper_override_date || "";
      today = d.today || today;
      f.countdown_mode.value = d.countdown_mode || "auto";
      f.countdown_title.value = d.countdown_title || "";
      f.countdown_date.value = d.countdown_date || "";
      syncCountdown();
      f.weather_location.value = d.weather_location || "";
      f.weather_lat.value = d.weather_lat ? String(d.weather_lat) : "";
      f.weather_lon.value = d.weather_lon ? String(d.weather_lon) : "";
      f.weather_unit.value = d.weather_unit || "fahrenheit";
      wxPickWrap.hidden = true;
      wxStatus.textContent = "";
      netsYou.textContent = d.your_address_trusted
        ? "This device is on a trusted network."
        : "This device isn’t on a trusted network, so the wall display only opens here while you’re signed in.";
      Object.keys(tokens).forEach(function (k) {
        f[k].value = ""; // never shown again once saved
        f[k].placeholder = d[k + "_set"] ? "Saved — leave blank to keep it" : "Paste the " + tokens[k];
      });
      dtClear.hidden = !d.donetick_token_set;
      clears.forEach(function (b) { b.hidden = !d[b.dataset.token + "_set"]; });
      dtSource.textContent = d.uses_main_donetick
        ? (d.main_donetick_configured
          ? "Using the dashboard’s Donetick add-on (Main Dashboard → Add-ons). Fill these in to use a different Donetick or token for the wall display."
          : "Not connected yet. Enter Donetick’s address and an API token here, or set up the dashboard’s Donetick add-on to share it.")
        : "The wall display uses its own Donetick settings below.";
      displays.textContent = d.enabled
        ? (d.displays === 1 ? "1 wall display is connected right now." : d.displays + " wall displays are connected right now.")
        : "";
      hookText(!!d.voice_webhook_token_set);
    }

    function put(body, done) {
      submit.disabled = true;
      fail("");
      say("Saving…");
      return fetch("/api/big-screen/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json", Accept: "application/json" },
        body: JSON.stringify(body)
      }).then(function (r) {
        if (r.status === 401) { reauth(); return; }
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (!r.ok) throw new Error(d.error || "Couldn’t save (" + r.status + ").");
          saved = d;
          reset();
          say("Saved. Open wall displays update by themselves.");
          var c = d.donetick_check;
          if (!c) showCheck("");
          else if (c.ok) {
            var msg = "Connected to Donetick: " + c.tasks + " open task" + (c.tasks === 1 ? "" : "s") + ".";
            var missing = [];
            if (c.members_ok) msg += " " + c.members + " circle member" + (c.members === 1 ? "" : "s") + " with points.";
            else missing.push("points (" + c.members_error + "; that needs a Donetick Plus account)");
            if (!c.history_ok) missing.push("done-today counts (" + c.history_error + ")");
            if (missing.length) msg += " The people board can’t show " + missing.join(" or ") + ".";
            showCheck(msg, missing.length > 0);
          }
          else showCheck("Donetick: " + c.error, true);
          var hc = d.ha_check;
          haStatus.textContent = !hc ? "" : hc.ok
            ? "Connected to Home Assistant: " + hc.lights + (hc.lights === 1 ? " light." : " lights.")
            : "Home Assistant: " + hc.error + ".";
          var bk = d.beaconcal_check;
          if (bk) bcalStatus.textContent = bk.ok ? "Events added on the wall go to BeaconCal’s “" + bk.calendar + "” calendar." : "Events added on the wall can’t go to BeaconCal: " + bk.error + ".";
          (d.member_checks || []).forEach(function (mc) {
            var line = mc.ok ? mc.name + "’s token works: " + mc.tasks + " open task" + (mc.tasks === 1 ? "" : "s") + "." : mc.name + "’s token: " + mc.error;
            dtCheck.textContent = (dtCheck.hidden ? "" : dtCheck.textContent + " ") + line;
            dtCheck.hidden = false;
            if (!mc.ok) dtCheck.classList.add("is-bad");
          });
          if (d.new_webhook_token) {
            hookToken.value = d.new_webhook_token;
            hookNew.hidden = false;
            hookToken.focus();
            hookToken.select();
          }
          if (done) done(d);
        });
      }).catch(function (err) {
        say("");
        fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was saved." : err.message);
      }).then(function () { submit.disabled = false; });
    }

    addMember.addEventListener("click", function () {
      if (memberList.children.length >= maxMembers) return;
      var row = memberRow({});
      memberList.append(row);
      syncAdd();
      row.querySelector("input").focus();
    });
    dtClear.addEventListener("click", function () {
      if (!window.confirm("Remove the wall display’s saved Donetick token?")) return;
      put({ donetick_token: "" });
    });
    clears.forEach(function (b) {
      b.addEventListener("click", function () {
        var body = {};
        body[b.dataset.token] = "";
        put(body);
      });
    });
    hookGenerate.addEventListener("click", function () {
      if (saved && saved.voice_webhook_token_set &&
        !window.confirm("Replace the webhook token? Anything using the old one stops working until you give it the new one.")) return;
      put({ generate_webhook_token: true });
    });
    hookClear.addEventListener("click", function () {
      if (!window.confirm("Turn off the voice webhook? Its token is deleted.")) return;
      hookNew.hidden = true;
      put({ voice_webhook_token: "" });
    });
    form.addEventListener("input", function () { say(""); fail(""); });

    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var ms = members();
      for (var i = 0; i < ms.length; i++) {
        if (!ms[i].name) {
          fail("Every person on the roster needs a name.");
          memberList.children[i].querySelector("input").focus();
          return;
        }
        for (var k = 0; k < i; k++) {
          if (ms[i].donetick_user_id > 0 && ms[k].donetick_user_id === ms[i].donetick_user_id) {
            fail(ms[k].name + " and " + ms[i].name + " have the same Donetick account. Each person needs their own.");
            memberList.children[i].querySelector('[data-k="acct"]:not([hidden]), [data-k="uid"]').focus();
            return;
          }
        }
        if (ms[i].pin && !/^[0-9]{4}$/.test(ms[i].pin)) {
          fail(ms[i].name + "’s PIN needs to be exactly 4 digits.");
          memberList.children[i].querySelector('[data-k="pin"]').focus();
          return;
        }
      }
      var body = {
        enabled: f.enabled.checked,
        title: f.title.value.trim(),
        members: ms,
        show_calendar: f.show_calendar.checked,
        show_timers: f.show_timers.checked,
        show_note: f.show_note.checked,
        show_unassigned: f.show_unassigned.checked,
        show_photos: f.show_photos.checked,
        show_map: f.show_map.checked,
        donetick_url: f.donetick_url.value.trim(),
        voice_ws_url: f.voice_ws_url.value.trim(),
        ai_endpoint_url: f.ai_endpoint_url.value.trim(),
        beaconcal_url: f.beaconcal_url.value.trim(),
        beaconcal_calendar_id: f.beaconcal_calendar_id.value.trim(),
        beaconcal_write_calendar_id: parseInt(f.beaconcal_write_calendar_id.value, 10) || 0,
        immich_url: f.immich_url.value.trim(),
        immich_album: f.immich_album.value,
        ha_url: f.ha_url.value.trim(),
        map_mode: f.map_mode.value,
        map_config_json: f.map_config_json.value.trim(),
        wall_nets: f.wall_nets.value.trim(),
        newspaper_minutes: parseInt(f.newspaper_minutes.value, 10) || 0,
        masthead_title: f.masthead_title.value.trim(),
        voice_button_label: f.voice_button_label.value.trim(),
        supper_week: FRONT_DAYS.reduce(function (o, day) { o[day] = f["supper_" + day].value.trim(); return o; }, {}),
        supper_override_text: f.supper_override_text.value.trim(),
        supper_override_date: f.supper_override_date.value,
        countdown_mode: f.countdown_mode.value,
        countdown_title: f.countdown_title.value.trim(),
        countdown_date: f.countdown_date.value,
        weather_location: f.weather_location.value.trim(),
        weather_lat: parseFloat(f.weather_lat.value) || 0,
        weather_lon: parseFloat(f.weather_lon.value) || 0,
        weather_unit: f.weather_unit.value,
        tandoor_url: f.tandoor_url.value.trim(),
        tandoor_meal_type: f.tandoor_meal_type.value.trim()
      };
      if (body.supper_override_text && !body.supper_override_date) {
        fail("Pick the day for tonight’s special (or tap Tonight).");
        f.supper_override_date.focus();
        return;
      }
      if (body.countdown_mode === "pinned" && (!body.countdown_title || !body.countdown_date)) {
        fail("A pinned countdown needs an event name and a date.");
        (body.countdown_title ? f.countdown_date : f.countdown_title).focus();
        return;
      }
      if (body.tandoor_url && !f.tandoor_token.value.trim() && !(saved && saved.tandoor_token_set)) {
        fail("Paste a Tandoor API token too (Tandoor → Settings → API), or leave the address blank.");
        f.tandoor_token.focus();
        return;
      }
      if (body.weather_location && !body.weather_lat && !body.weather_lon) {
        fail("Look the weather place up (or type its latitude and longitude).");
        f.weather_location.focus();
        return;
      }
      Object.keys(tokens).forEach(function (k) {
        var v = f[k].value.trim();
        if (v) body[k] = v;
      });
      if (body.donetick_url && !body.donetick_token && !(saved && saved.donetick_token_set)) {
        fail("Paste a Donetick API token too, or leave the address blank to use the dashboard’s Donetick add-on.");
        f.donetick_token.focus();
        return;
      }
      if (body.enabled && (body.donetick_url || (saved && !saved.uses_main_donetick) || body.donetick_token)) showCheck("Checking Donetick…");
      put(body);
    });

    adminDlg.addEventListener("close", function () {
      reset(); // drop unsaved changes
      say("");
      fail("");
      showCheck("");
      hookNew.hidden = true;
      hookToken.value = "";
    });

    // Home Map floors: uploaded and replaced here (not part of Save Big
    // Screen); pins are placed on the wall's map.
    var floorList = form.querySelector('[data-role="map-floors"]');
    var floorName = form.querySelector('[data-role="map-floor-name"]');
    var floorFile = form.querySelector('[data-role="map-floor-file"]');
    var floorAdd = form.querySelector('[data-role="map-floor-add"]');
    var floorStatus = form.querySelector('[data-role="map-floor-status"]');
    function floorCall(method, url, body) {
      return fetch(url, { method: method, headers: { Accept: "application/json" }, body: body }).then(function (r) {
        if (r.status === 401) { reauth(); throw new Error(""); }
        if (r.status === 204) return {};
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (!r.ok) throw new Error(d.error || "The map didn’t take that (" + r.status + ").");
          return d;
        });
      });
    }
    function floorFail(err) {
      if (err.message) floorStatus.textContent = err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message;
    }
    function floorRow(fl) {
      var name = el("input", { type: "text", "class": "name-input", maxlength: "40", "aria-label": "Name of " + fl.name, value: fl.name });
      var thumb = el("img", { alt: "", src: "/api/big-screen/map/floors/" + encodeURIComponent(fl.id) + "/svg?v=" + fl.v });
      var pins = el("span", { "class": "map-floor-pins" }, fl.pins + (fl.pins === 1 ? " pin" : " pins"));
      var rename = el("button", { type: "button", "class": "btn btn-small" }, "Rename");
      var file = el("input", { type: "file", accept: ".svg,image/svg+xml", "class": "map-floor-file", "aria-label": "New SVG for " + fl.name, tabindex: "-1" });
      var replace = el("button", { type: "button", "class": "btn btn-small" }, "Replace SVG");
      var del = el("button", { type: "button", "class": "btn btn-small btn-danger" }, "Delete");
      var url = "/api/big-screen/map/floors/" + encodeURIComponent(fl.id);
      rename.addEventListener("click", function () {
        var fd = new FormData();
        fd.append("name", name.value.trim());
        floorCall("PUT", url, fd).then(function () { floorStatus.textContent = "Renamed."; loadFloors(); }).catch(floorFail);
      });
      replace.addEventListener("click", function () { file.click(); });
      file.addEventListener("change", function () {
        if (!file.files.length) return;
        var fd = new FormData();
        fd.append("svg", file.files[0]);
        floorStatus.textContent = "Uploading…";
        floorCall("PUT", url, fd).then(function () { floorStatus.textContent = "Replaced. Its pins stay where they were."; loadFloors(); }).catch(floorFail);
      });
      del.addEventListener("click", function () {
        if (!del.dataset.armed) {
          del.dataset.armed = "1";
          del.textContent = fl.pins ? "Delete it and its " + fl.pins + (fl.pins === 1 ? " pin?" : " pins?") : "Really delete?";
          return;
        }
        floorCall("DELETE", url).then(function () { floorStatus.textContent = "Deleted."; loadFloors(); }).catch(floorFail);
      });
      return el("li", { "class": "map-floor-row" }, [thumb, name, pins, rename, replace, file, del]);
    }
    function loadFloors() {
      return floorCall("GET", "/api/big-screen/map/floors").then(function (d) {
        floorList.textContent = "";
        (d.floors || []).forEach(function (fl) { floorList.append(floorRow(fl)); });
        floorAdd.disabled = (d.floors || []).length >= (d.max_floors || 8);
        if (floorAdd.disabled) floorStatus.textContent = "That’s the most floors the map holds.";
      }).catch(floorFail);
    }
    floorAdd.addEventListener("click", function () {
      if (!floorName.value.trim()) { floorStatus.textContent = "Name the floor first."; floorName.focus(); return; }
      if (!floorFile.files.length) { floorStatus.textContent = "Choose the floor’s SVG."; return; }
      var fd = new FormData();
      fd.append("name", floorName.value.trim());
      fd.append("svg", floorFile.files[0]);
      floorAdd.disabled = true;
      floorStatus.textContent = "Uploading…";
      floorCall("POST", "/api/big-screen/map/floors", fd).then(function () {
        floorName.value = "";
        floorFile.value = "";
        floorStatus.textContent = "Added. Open the wall’s Home Map to place its pins.";
        return loadFloors();
      }).catch(function (err) { floorAdd.disabled = false; floorFail(err); });
    });

    bigAdmin = {
      load: function () {
        return fetch("/api/big-screen/settings", { headers: { Accept: "application/json" } })
          .then(function (r) {
            if (r.status === 401) { reauth(); return; }
            if (!r.ok) throw new Error("Couldn’t load the Big Screen settings (" + r.status + ").");
            return r.json().then(function (d) {
              saved = d;
              reset();
              loadFloors();
              if (d.immich_url && d.immich_token_set && !albums) loadAlbums(true);
              if (d.beaconcal_url && d.beaconcal_token_set && !bcalCals) loadBcalCals();
              // Only when there's a Donetick and a token to ask with.
              var anyToken = d.donetick_token_set || (d.members || []).some(function (m) { return m.donetick_token_set; });
              var dtSet = d.uses_main_donetick ? d.main_donetick_configured : (d.donetick_url && anyToken);
              if (!dtAccounts && dtSet) loadAccounts(true);
              else if (!dtAccounts) accountsStatus.textContent = "Connect Donetick (Donetick tab) to pick each person’s account from a list.";
            });
          })
          .catch(function (err) {
            fail(err instanceof TypeError ? "Couldn’t reach Outpost Hub to load the Big Screen settings." : err.message);
          });
      }
    };
  }

  // ---- Admin panel tabs ----

  function setupAdminTabs() {
    // Each context (Main Dashboard, Big Screen) has its own tab list.
    Array.prototype.forEach.call(adminDlg.querySelectorAll('[role="tablist"]'), setupTabList);
  }

  function setupTabList(list) {
    var tabs = Array.prototype.slice.call(list.querySelectorAll('[role="tab"]'));
    function select(tab, focus) {
      tabs.forEach(function (t) {
        var on = t === tab;
        t.setAttribute("aria-selected", on ? "true" : "false");
        t.tabIndex = on ? 0 : -1;
        document.getElementById(t.getAttribute("aria-controls")).hidden = !on;
      });
      if (focus) tab.focus();
    }
    tabs.forEach(function (t, i) {
      t.addEventListener("click", function () { select(t, false); });
      t.addEventListener("keydown", function (e) {
        var next = null;
        if (e.key === "ArrowRight") next = tabs[(i + 1) % tabs.length];
        else if (e.key === "ArrowLeft") next = tabs[(i - 1 + tabs.length) % tabs.length];
        else if (e.key === "Home") next = tabs[0];
        else if (e.key === "End") next = tabs[tabs.length - 1];
        if (next) { e.preventDefault(); select(next, true); }
      });
    });
  }

  // ---- Backup & Restore ----

  // Messages can land below the fold of a tall dialog on short screens.
  function reveal(el) { if (el.scrollIntoView) el.scrollIntoView({ block: "nearest" }); }

  function showBox(role, msg) {
    var box = dialogPart(adminDlg, role);
    box.textContent = msg;
    box.hidden = !msg;
    if (msg) reveal(box);
  }

  function setText(role, msg) {
    var el = dialogPart(adminDlg, role);
    el.textContent = msg;
    if (msg) reveal(el);
  }

  function formatBytes(n) {
    if (n < 1024) return n + " bytes";
    if (n < 1024 * 1024) return Math.round(n / 1024) + " KB";
    return (n / 1024 / 1024).toFixed(1) + " MB";
  }

  // Session over: sign in again, then come back to this tab.
  function reauth() {
    setSignedIn(false);
    adminDlg.close();
    openSignIn(openAdmin);
  }

  function errorFrom(r, fallback) {
    return r.json().catch(function () { return {}; }).then(function (d) {
      throw new Error(d.error || fallback + " (" + r.status + ").");
    });
  }

  function setupBackup() {
    var backupBtn = dialogPart(adminDlg, "backup");
    var fileInput = dialogPart(adminDlg, "restore-file");
    var restoreBtn = dialogPart(adminDlg, "restore");
    var nameEl = dialogPart(adminDlg, "restore-name");

    backupBtn.addEventListener("click", function () {
      backupBtn.disabled = true;
      showBox("backup-error", "");
      setText("backup-status", "Preparing backup…");
      fetch("/api/backup", { headers: { Accept: "application/vnd.sqlite3" } })
        .then(function (r) {
          if (r.status === 401) { setText("backup-status", ""); reauth(); return; }
          if (!r.ok) return errorFrom(r, "Couldn’t create a backup");
          var m = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") || "");
          var name = m ? m[1] : "outpost-hub-backup.db";
          return r.blob().then(function (blob) {
            var url = URL.createObjectURL(blob);
            var a = document.createElement("a");
            a.href = url;
            a.download = name;
            a.hidden = true;
            document.body.appendChild(a);
            a.click();
            a.remove();
            setTimeout(function () { URL.revokeObjectURL(url); }, 10000);
            setText("backup-status", "Backup downloaded: " + name + " (" + formatBytes(blob.size) + ").");
          });
        })
        .catch(function (err) {
          setText("backup-status", "");
          showBox("backup-error", err instanceof TypeError ? "Couldn’t reach Outpost Hub, so no backup was made." : err.message);
        })
        .then(function () { backupBtn.disabled = false; });
    });

    fileInput.addEventListener("change", function () {
      var f = fileInput.files[0];
      showBox("restore-error", "");
      setText("restore-status", "");
      nameEl.textContent = f ? f.name + " (" + formatBytes(f.size) + ")" : "No file chosen";
      restoreBtn.disabled = !f;
    });

    restoreBtn.addEventListener("click", function () {
      var f = fileInput.files[0];
      if (!f) return;
      var question = "Replace the current dashboard with the backup “" + f.name + "”?\n\n" +
        "The title, groups, card names, order, icons and hidden cards will all be replaced. " +
        "Changes made since the backup was taken will be lost.";
      if (state && dirty) question += "\n\nYour unsaved layout changes will be discarded.";
      if (!window.confirm(question)) return;

      var body = new FormData();
      body.append("file", f);
      restoreBtn.disabled = true;
      fileInput.disabled = true;
      showBox("restore-error", "");
      setText("restore-status", "Checking and restoring the backup…");
      fetch("/api/restore", { method: "POST", headers: { Accept: "application/json" }, body: body })
        .then(function (r) {
          if (r.status === 401) { setText("restore-status", ""); reauth(); return; }
          if (!r.ok) return errorFrom(r, "Couldn’t restore the backup");
          return r.json().then(function (d) {
            setText("restore-status", "Restored “" + d.title + "”. Reloading the dashboard…");
            // Everything on the page may have changed, including an open
            // edit session, which can no longer be saved: start fresh.
            dirty = false;
            setTimeout(function () { window.location.reload(); }, 900);
            return "done";
          });
        })
        .then(function (done) {
          if (done) return;
          restoreBtn.disabled = !fileInput.files[0];
          fileInput.disabled = false;
        })
        .catch(function (err) {
          setText("restore-status", "");
          showBox("restore-error", err instanceof TypeError ? "Couldn’t reach Outpost Hub, so nothing was restored." : err.message);
          restoreBtn.disabled = !fileInput.files[0];
          fileInput.disabled = false;
        });
    });

    adminDlg.addEventListener("close", function () {
      showBox("backup-error", "");
      showBox("restore-error", "");
      setText("backup-status", "");
      if (!fileInput.disabled) {
        setText("restore-status", "");
        fileInput.value = "";
        nameEl.textContent = "No file chosen";
        restoreBtn.disabled = true;
      }
    });
  }

  function signOut() {
    if (state && dirty && !window.confirm("Sign out and discard your unsaved layout changes?")) return;
    fetch("/api/auth/logout", { method: "POST" })
      // Leave edit mode even if the request failed; a reload shows the real state.
      .catch(function () {})
      .then(function () {
        if (adminDlg.open) adminDlg.close();
        state = null;
        dirty = false;
        setMode(false);
        setSignedIn(false);
        startBtn.focus();
      });
  }

  // ---- card animations (Rive), chosen per card in Edit mode ----
  //
  // HOW TO SWAP A CARD ANIMATION: open Edit mode, click ✨ on the card and
  // pick another animation, or upload a .riv. Uploading a file with the
  // same name as an existing one replaces it on every card that uses it.
  // Uploads are kept in <data dir>/rive. Saved per card as rive_asset
  // ("movie-watcher.riv" built in, "custom:<file>.riv" uploaded),
  // rive_loop ("" = like the theme, visible, hover, focus or always),
  // rive_enabled and rive_state (the state machine; "" = "card"). Works
  // the same on custom cards.

  var riveDlg = null, riveItem = null, riveSeq = 0, riveList = null;
  var LOOPS = { visible: "While on screen", hover: "On hover or focus", focus: "On keyboard focus", always: "Always", disabled: "Off" };

  function riveButton(it) {
    var label = "Animation for “" + it.name + "”" + (it.riveAsset ? ": " + riveLabel(it.riveAsset) + (it.riveEnabled === false ? " (off)" : "") : "");
    var b = iconButton("✨", label, "rive:" + it.host, false, function () { openRiveDialog(it); });
    b.classList.add("rive-btn");
    if (it.riveAsset && it.riveEnabled !== false) b.classList.add("is-set");
    return b;
  }

  function riveLabel(ref) {
    var name = ref.replace(/^custom:/, "").replace(/\.riv$/, "").replace(/[-_]+/g, " ");
    return name.charAt(0).toUpperCase() + name.slice(1) + (ref.indexOf("custom:") === 0 ? " (uploaded)" : "");
  }

  function changedRive() {
    var out = {};
    state.groups.concat([{ items: state.hidden }]).forEach(function (g) {
      g.items.forEach(function (it) {
        if (it.riveChanged) {
          out[it.host] = it.riveAsset
            ? { asset: it.riveAsset, loop: it.riveLoop, enabled: it.riveEnabled, state: it.riveState }
            : { asset: "", loop: "" };
        }
      });
    });
    return out;
  }

  function rpart(role) { return riveDlg.querySelector('[data-role="' + role + '"]'); }

  function riveError(msg) {
    var box = rpart("error");
    box.textContent = msg;
    box.hidden = !msg;
  }

  function setupRiveDialog() {
    riveDlg = document.getElementById("rive-dialog");
    if (!riveDlg) return;
    rpart("asset").addEventListener("change", function () {
      syncRiveOptions();
      riveError("");
    });
    rpart("enabled").addEventListener("change", syncRiveOptions);
    rpart("file").addEventListener("change", function () {
      var f = rpart("file").files[0];
      if (f) uploadRive(f);
    });
    rpart("apply").addEventListener("click", function () {
      if (!riveItem) return;
      var asset = rpart("asset").value;
      var loop = asset ? rpart("loop").value : "";
      var enabled = !asset || rpart("enabled").checked;
      var st = asset ? rpart("state").value.trim() : "";
      if (st && !/^[A-Za-z0-9 _-]{1,64}$/.test(st)) {
        riveError("The state machine name may only use letters, digits, spaces, - and _.");
        rpart("state").focus();
        return;
      }
      if (asset !== riveItem.riveAsset || (asset && (loop !== riveItem.riveLoop || enabled !== riveItem.riveEnabled || st !== riveItem.riveState))) {
        riveItem.riveAsset = asset;
        riveItem.riveLoop = loop;
        riveItem.riveEnabled = enabled;
        riveItem.riveState = st;
        riveItem.riveChanged = true;
        riveDlg.close("apply");
      } else {
        riveDlg.close("");
      }
    });
    riveDlg.addEventListener("close", function () {
      var host = riveItem && riveItem.host;
      riveSeq++; // ignore uploads and lists that arrive after closing
      riveItem = null;
      if (riveDlg.returnValue === "apply") changed("rive:" + host);
      else if (host) {
        var b = editor.querySelector('[data-focus="rive:' + host + '"]');
        if (b) b.focus();
      }
    });
  }

  // The playback options only apply with an animation, and the mode and
  // state machine only while it's on.
  function syncRiveOptions() {
    var has = !!rpart("asset").value;
    var on = rpart("enabled").checked;
    rpart("options").classList.toggle("is-off", !has);
    rpart("enabled").disabled = !has;
    rpart("loop").disabled = rpart("state").disabled = !has || !on;
  }

  function openRiveDialog(it) {
    if (!riveDlg || typeof riveDlg.showModal !== "function") return;
    riveItem = it;
    riveDlg.returnValue = "";
    rpart("name").textContent = it.name;
    rpart("file").value = "";
    rpart("status").textContent = "";
    rpart("off-note").hidden = riveEnabled;
    riveError("");
    rpart("loop").value = it.riveLoop || "";
    rpart("enabled").checked = it.riveEnabled !== false;
    rpart("state").value = it.riveState || "";
    rpart("theme-loop").textContent = "Like the theme (" + (LOOPS[riveDlg.dataset.themeLoop] || LOOPS.visible).toLowerCase() + ")";
    fillRiveOptions(it.riveAsset);
    syncRiveOptions();
    riveDlg.showModal();
    loadRiveList(it.riveAsset);
  }

  // fillRiveOptions lists None, the built-in animations and the uploaded
  // ones, selecting ref. A saved reference that's missing stays listed.
  function fillRiveOptions(ref) {
    var sel = rpart("asset");
    sel.textContent = "";
    sel.appendChild(el("option", { value: "" }, "None"));
    var assets = (riveList && riveList.assets) || [];
    var groups = [["Built in", assets.filter(function (a) { return !a.custom; })],
      ["Uploaded", assets.filter(function (a) { return a.custom; })]];
    var found = !ref;
    groups.forEach(function (g) {
      if (!g[1].length) return;
      var og = el("optgroup", { label: g[0] });
      g[1].forEach(function (a) {
        og.appendChild(el("option", { value: a.asset }, riveLabel(a.asset).replace(" (uploaded)", "") +
          (a.custom ? " · " + kb(a.bytes) : "")));
        if (a.asset === ref) found = true;
      });
      sel.appendChild(og);
    });
    if (!found) sel.appendChild(el("option", { value: ref }, riveLabel(ref) + " (missing)"));
    sel.value = ref || "";
  }

  function loadRiveList(select) {
    var my = ++riveSeq;
    return fetch("/api/rive", { headers: { Accept: "application/json" }, cache: "no-store" })
      .then(function (r) {
        if (r.status === 401) { riveDlg.close(); setSignedIn(false); showError("Your session ended. Sign in again, then click Save changes."); openSignIn(null); return null; }
        if (!r.ok) throw new Error("Couldn’t list the animations (" + r.status + ").");
        return r.json();
      })
      .then(function (d) {
        if (!d || my !== riveSeq) return;
        riveList = d;
        fillRiveOptions(select);
        syncRiveOptions();
        rpart("folder").textContent = d.folder;
      })
      .catch(function (err) { if (my === riveSeq) riveError(err instanceof TypeError ? "Couldn’t reach Outpost Hub." : err.message); });
  }

  function uploadRive(file) {
    riveError("");
    var max = (riveList && riveList.max_size) || 8 << 20;
    if (!/\.riv$/i.test(file.name)) { riveError("Choose a .riv file (exported from Rive)."); return; }
    if (!file.size) { riveError("That file is empty."); return; }
    if (file.size > max) { riveError("That file is " + kb(file.size) + ". Animations can be at most " + kb(max) + "."); return; }
    var my = ++riveSeq;
    var fd = new FormData();
    fd.append("file", file);
    rpart("status").textContent = "Uploading…";
    fetch("/api/rive", { method: "POST", body: fd, headers: { Accept: "application/json" } })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (my !== riveSeq) return;
          if (r.status === 401) throw new Error("Your session ended. Close this, sign in again and retry.");
          if (!r.ok) throw new Error(d.error || "Upload failed (" + r.status + ").");
          var a = d.asset;
          return loadRiveList(a.asset).then(function () {
            rpart("trigger").disabled = false;
            rpart("status").textContent = (d.replaced ? "Replaced " : "Uploaded ") + a.name + " · " + kb(a.bytes) +
              (d.replaced ? ". Every card using it gets the new version." : ". Click Use this animation, then Save changes.");
          });
        });
      })
      .catch(function (err) {
        if (my !== riveSeq) return;
        rpart("status").textContent = "";
        riveError(err instanceof TypeError ? "Couldn’t reach Outpost Hub. Check the connection and try again." : err.message);
      })
      .then(function () { rpart("file").value = ""; });
  }

  function changedIcons() {
    var out = {};
    state.groups.concat([{ items: state.hidden }]).forEach(function (g) {
      g.items.forEach(function (it) { if (it.iconChanged) out[it.host] = it.iconRef; });
    });
    return out;
  }

  function part(role) { return dlg.querySelector('[data-role="' + role + '"]'); }

  function setupIconDialog() {
    dlg = document.getElementById("icon-dialog");
    if (!dlg) return;
    part("file").addEventListener("change", function () {
      var f = part("file").files[0];
      if (f) uploadIcon(f);
    });
    part("apply").addEventListener("click", function () {
      if (!dlgItem || !dlgPending) return;
      setItemIcon(dlgItem, dlgPending, dlgPending);
      dlg.close("apply");
    });
    part("remove").addEventListener("click", function () {
      if (!dlgItem) return;
      setItemIcon(dlgItem, "", "");
      dlg.close("remove");
    });
    dlg.addEventListener("close", function () {
      var host = dlgItem && dlgItem.host;
      dlgSeq++; // ignore uploads that finish after closing
      dlgItem = dlgPending = null;
      if (dlg.returnValue === "apply" || dlg.returnValue === "remove") changed("icon:" + host);
      else if (host) {
        var b = editor.querySelector('[data-focus="icon:' + host + '"]');
        if (b) b.focus();
      }
    });
  }

  function setItemIcon(it, ref, url) {
    it.iconRef = ref;
    it.icon = url;
    it.iconChanged = true;
  }

  function openIconDialog(it) {
    if (!dlg || typeof dlg.showModal !== "function") return;
    dlgItem = it;
    dlgPending = null;
    dlg.returnValue = "";
    part("name").textContent = it.name;
    swapIcon(part("current"), it.name, it.icon);
    swapIcon(part("preview"), it.name, "");
    part("preview").classList.add("icon-empty");
    part("file").value = "";
    part("status").textContent = "";
    dialogError("");
    part("apply").disabled = true;
    part("remove").hidden = !it.iconRef;
    dlg.showModal();
  }

  function swapIcon(slot, name, src) {
    slot.textContent = "";
    slot.dataset.letter = initial(name);
    if (src) {
      var img = el("img", { src: src, alt: "", width: "72", height: "72" });
      img.addEventListener("error", function () { img.remove(); });
      slot.appendChild(img);
    }
  }

  function dialogError(msg) {
    var box = part("error");
    box.textContent = msg;
    box.hidden = !msg;
  }

  function uploadIcon(file) {
    dialogError("");
    part("apply").disabled = true;
    dlgPending = null;
    if (file.size > MAX_UPLOAD) {
      dialogError("That file is " + kb(file.size) + ". Images can be at most 5 MB.");
      return;
    }
    var seq = ++dlgSeq;
    var fd = new FormData();
    fd.append("name", dlgItem.host);
    fd.append("file", file);
    part("status").textContent = "Uploading…";
    fetch("/api/icons", { method: "POST", body: fd, headers: { Accept: "application/json" } })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (seq !== dlgSeq) return;
          if (!r.ok) throw new Error(d.error || "Upload failed (" + r.status + ").");
          dlgPending = d.icon;
          swapIcon(part("preview"), dlgItem.name, d.icon);
          part("preview").classList.remove("icon-empty");
          part("status").textContent = d.resized
            ? "Resized from " + d.source_width + "×" + d.source_height + " to " + d.width + "×" + d.height + " px · " + kb(d.bytes)
            : "Kept at " + d.width + "×" + d.height + " px · " + kb(d.bytes);
          part("apply").disabled = false;
          part("apply").focus();
        });
      })
      .catch(function (err) {
        if (seq !== dlgSeq) return;
        part("status").textContent = "";
        dialogError(err instanceof TypeError ? "Couldn’t reach Outpost Hub. Check the connection and try again." : err.message);
      });
  }

  function kb(n) {
    return n < 1024 ? n + " bytes" : n < 1048576 ? (n / 1024).toFixed(1) + " KB" : (n / 1048576).toFixed(1) + " MB";
  }

  // ---- drag and drop (mouse); every move also has a button ----

  function draggable(li, host) {
    li.addEventListener("dragstart", function (e) {
      if (e.target.closest && e.target.closest("select, input, button")) return;
      dragHost = host;
      e.dataTransfer.effectAllowed = "move";
      e.dataTransfer.setData("text/plain", host);
      li.classList.add("dragging");
    });
    li.addEventListener("dragend", function () {
      dragHost = null;
      li.classList.remove("dragging");
      editor.querySelectorAll(".drop-before, .drop-after, .drop-target").forEach(function (n) {
        n.classList.remove("drop-before", "drop-after", "drop-target");
      });
    });
  }

  function dropZone(grid, g) {
    function position(e) {
      var card = e.target.closest && e.target.closest(".edit-card");
      if (!card || !grid.contains(card) || card.dataset.host === dragHost) return { card: null };
      var r = card.getBoundingClientRect();
      // Grids flow left to right, so compare horizontally when cards share a row.
      var after = r.width < grid.clientWidth * 0.9
        ? e.clientX > r.left + r.width / 2
        : e.clientY > r.top + r.height / 2;
      return { card: card, after: after };
    }
    grid.addEventListener("dragover", function (e) {
      if (!dragHost) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "move";
      grid.classList.add("drop-target");
      grid.querySelectorAll(".drop-before, .drop-after").forEach(function (n) { n.classList.remove("drop-before", "drop-after"); });
      var p = position(e);
      if (p.card) p.card.classList.add(p.after ? "drop-after" : "drop-before");
    });
    grid.addEventListener("dragleave", function (e) {
      if (!grid.contains(e.relatedTarget)) grid.classList.remove("drop-target");
    });
    grid.addEventListener("drop", function (e) {
      if (!dragHost) return;
      e.preventDefault();
      var host = dragHost;
      var p = position(e);
      var list = g ? g.items : state.hidden;
      var index = list.length;
      if (p.card) {
        index = list.findIndex(function (x) { return x.host === p.card.dataset.host; }) + (p.after ? 1 : 0);
        var from = findItem(host);
        // Removing the card first shifts later positions in the same list.
        if (from.list === list && from.index < index) index--;
      }
      moveTo(host, g, index);
      changed();
    });
  }

  // ---- helpers ----

  function el(tag, attrs, children) {
    var n = document.createElement(tag);
    if (attrs) Object.keys(attrs).forEach(function (k) {
      if (k === "value") n.value = attrs[k];
      else n.setAttribute(k, attrs[k]);
    });
    if (children != null) {
      (Array.isArray(children) ? children : [children]).forEach(function (c) {
        if (c != null) n.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
      });
    }
    return n;
  }

  function initial(name) {
    var m = /[\p{L}\p{N}]/u.exec(name || "");
    return m ? m[0].toUpperCase() : "?";
  }

  function attachIconFallbacks(root) {
    root.querySelectorAll(".icon img").forEach(function (img) {
      if (img.complete && img.naturalWidth === 0 && img.src) img.remove();
      else img.addEventListener("error", function () { img.remove(); });
    });
  }
})();

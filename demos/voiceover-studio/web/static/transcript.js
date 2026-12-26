// Transcript: shows the text that the speech stage recognized for one recording.
// A unit inside an applied cut has a strike-through. A unit inside a suggestion that
// is not applied has a dotted underline. A click on a unit asks the preview to move
// to its time. A drag, or a click and a shift-click, selects units: see "Selection".
// On a touch screen a long press selects, and a tap sets an end: see "Touch".
// The button "用作脚本" stores the text as the script.
//
// The panel gets transcript.json only after a detection ends, or when the review
// panel shows an EDL for the first time. So a page with no detection makes no
// request for a transcript that cannot exist.
//
// removed() copies the Go rule edl.EDL.Removed (internal/edl/edl.go), as preview.js does.
// A unit counts as cut when its midpoint is inside a removed interval.
// Server text is shown with textContent only: no HTML from the server is parsed.
(function () {
  "use strict";

  var panels = new WeakMap();
  var nextId = 0; // the id of the last edit request, so a result matches its request

  // Characters that run together with no space: a Han, Hiragana, Katakana or Hangul
  // character, or punctuation outside ASCII. This is cjkSide in internal/align/join.go.
  // The rule must stay equal to it: the "old" text of a replacement is compared with the
  // JoinText of the server, and a different space gives 409 on every try.
  var CJK_SIDE = /^(?:[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]|(?![\x00-\x7f])\p{P})$/u;

  // joinGap tells whether JoinText puts a space between the units prev and next.
  // It reads the last and the first character by code point, not by UTF-16 unit.
  function joinGap(prev, next) {
    var last = Array.from(prev).pop();
    var first = Array.from(next)[0];
    return !(CJK_SIDE.test(last) && CJK_SIDE.test(first));
  }

  function el(tag, text, cls) {
    var e = document.createElement(tag);
    if (text !== undefined) e.textContent = text;
    if (cls) e.className = cls;
    return e;
  }

  function state(root) {
    var st = panels.get(root);
    if (!st) {
      st = { stale: true, loading: false, units: [], text: "", removed: [], suggested: [], sel: null, pending: null };
      panels.set(root, st);
    }
    return st;
  }

  function removed(edl) {
    var out = [];
    edl.segments.forEach(function (s) {
      if (s.decision === "rejected" || (!s.decision && s.suggestion)) return;
      if (s.action === "cut") {
        out.push({ start: s.start, end: s.end });
      } else if (s.action === "shorten") {
        out.push({ start: s.start + s.keep / 2, end: s.end - s.keep / 2 });
      }
    });
    return out;
  }

  // suggested() lists the intervals of suggestions that have no decision yet.
  function suggested(edl) {
    var out = [];
    edl.segments.forEach(function (s) {
      if (!s.decision && s.suggestion) out.push({ start: s.start, end: s.end });
    });
    return out;
  }

  function inside(list, mid) {
    return list.some(function (r) { return mid >= r.start && mid < r.end; });
  }

  function mark(st) {
    st.units.forEach(function (u) {
      var mid = (u.start + u.end) / 2;
      var cut = inside(st.removed, mid);
      u.node.classList.toggle("transcript-cut", cut);
      // A suggestion that is not applied gets its own mark, unless an applied cut covers the unit.
      u.node.classList.toggle("transcript-suggested", !cut && inside(st.suggested, mid));
    });
  }

  function parts(root) {
    return {
      text: root.querySelector(".transcript-text"),
      note: root.querySelector(".transcript-note"),
      use: root.querySelector(".transcript-use")
    };
  }

  function showNote(root, st, msg) {
    var p = parts(root);
    st.units = [];
    st.server = [];
    st.text = "";
    st.sel = null;
    st.anchor = undefined;
    closeReplace(root, st);
    paint(root, st);
    p.text.replaceChildren();
    p.note.textContent = msg;
    p.note.hidden = !msg;
    p.use.disabled = true;
  }

  function render(root, st, data) {
    var p = parts(root);
    p.text.replaceChildren();
    p.note.hidden = true;
    st.units = [];
    st.sel = null;
    st.anchor = undefined;
    st.text = data.text || "";
    // The server units, with the empty ones. A shown unit keeps its server index idx,
    // because the units with no text are not shown and so shift the positions.
    st.server = data.units;
    closeReplace(root, st);
    var prev = "";
    data.units.forEach(function (u, idx) {
      if (!u.text) return;
      if (prev && joinGap(prev, u.text)) {
        p.text.appendChild(document.createTextNode(" "));
      }
      var node = el("button", u.text, "transcript-unit");
      node.type = "button";
      node.title = u.start.toFixed(2) + " s";
      p.text.appendChild(node);
      st.units.push({ node: node, start: u.start, end: u.end, idx: idx });
      prev = u.text;
    });
    p.use.disabled = !st.text;
    mark(st);
    paint(root, st);
  }

  function load(root) {
    var st = state(root);
    if (st.loading) {
      // A newer detection ended while a request runs. Ask again when it returns.
      st.again = true;
      return;
    }
    st.loading = true;
    st.stale = false;
    fetch(root.dataset.transcript, { headers: { Accept: "application/json" } }).then(function (r) {
      if (r.status === 404) {
        // The body holds the fixed reason that the detection summary also shows.
        return r.json().then(function (b) {
          showNote(root, st, b.reason || "这段录音还没有识别文本。");
        }, function () {
          showNote(root, st, "这段录音还没有识别文本。");
        });
      }
      if (!r.ok) throw new Error("无法读取识别文本");
      return r.json().then(function (data) { render(root, st, data); });
    }).catch(function (err) {
      st.stale = true;
      showNote(root, st, err.message);
    }).then(function () {
      st.loading = false;
      if (st.again) {
        st.again = false;
        load(root);
      }
    });
  }

  // A finished detection replaces the transcript.
  document.addEventListener("pauses:done", function (ev) {
    var li = ev.target.closest && ev.target.closest("li");
    var root = li && li.querySelector(".review");
    if (root) state(root).stale = true;
  });

  // review.js sends the EDL after a load or a change. null means no detection ran.
  document.addEventListener("review:edl", function (ev) {
    var root = ev.target;
    if (!root || !root.classList || !root.classList.contains("review") || !root.querySelector(".transcript")) return;
    var st = state(root);
    if (!ev.detail) {
      st.stale = true;
      st.removed = [];
      st.suggested = [];
      showNote(root, st, "还没有找到停顿,所以没有识别文本。");
      return;
    }
    st.removed = removed(ev.detail);
    st.suggested = suggested(ev.detail);
    st.duration = ev.detail.source_duration;
    mark(st);
    if (st.stale) load(root);
  });

  // --- Selection -------------------------------------------------------------
  // The user selects a run of adjacent units with a drag, or with a click and then a
  // shift-click. The range runs from the start of the first unit to the end of the last.
  // A press that stays on one unit, with no shift key, is a plain click: it seeks.
  // The actions send "transcript:edit" and "transcript:audition". review.js sends the
  // request through its send(), and preview.js plays. Both are in other files.

  function indexOf(st, node) {
    var unit = node && node.closest ? node.closest(".transcript-unit") : null;
    for (var i = 0; i < st.units.length; i++) {
      if (st.units[i].node === unit) return i;
    }
    return -1;
  }

  function range(st) {
    if (!st.sel) return null;
    var first = st.units[st.sel.lo];
    var last = st.units[st.sel.hi];
    if (!first || !last) return null;
    var end = last.end;
    if (typeof st.duration === "number") end = Math.min(end, st.duration);
    return { start: Math.max(0, first.start), end: end };
  }

  function paint(root, st) {
    var r = range(st);
    // The field belongs to one selection. A new or a cleared selection closes it.
    if (st.rep && (!st.sel || st.sel.lo !== st.rep.lo || st.sel.hi !== st.rep.hi)) closeReplace(root, st);
    st.units.forEach(function (u, i) {
      u.node.classList.toggle("transcript-selected", !!st.sel && i >= st.sel.lo && i <= st.sel.hi);
    });
    var bar = root.querySelector(".transcript-actions");
    if (bar) {
      bar.hidden = !r;
      if (r) bar.querySelector(".transcript-range").textContent = rangeText(r);
    }
    var menu = root.querySelector(".transcript-menu");
    if (menu) {
      if (r) menu.querySelector(".transcript-range").textContent = rangeText(r);
      placeMenu(root, st);
    }
  }

  function rangeText(r) {
    return r.start.toFixed(2) + " - " + r.end.toFixed(2) + " 秒";
  }

  // --- Menu ------------------------------------------------------------------
  // A touch selection also opens a small menu at the selection. The menu sits inside
  // .transcript with position: absolute, so no browser toolbar or viewport change moves it.
  // It is a visual copy of .transcript-actions, which stays in the page flow and is the
  // group that a screen reader announces (the menu has aria-hidden).
  var MENU_GAP = 6;

  // placeMenu puts the menu next to the selection, where no unit is under it. It hides
  // the menu when no touch selection exists, or when the selection scrolled out of the
  // text box.
  function placeMenu(root, st) {
    var menu = root.querySelector(".transcript-menu");
    var box = root.querySelector(".transcript");
    var text = root.querySelector(".transcript-text");
    if (!menu || !box || !text) return;
    var first = st.sel && st.units[st.sel.lo];
    var last = st.sel && st.units[st.sel.hi];
    if (!st.menu || !first || !last) {
      menu.hidden = true;
      return;
    }
    var top = first.node.getClientRects()[0];
    var rects = last.node.getClientRects();
    var bottom = rects[rects.length - 1];
    var view = text.getBoundingClientRect();
    if (!top || !bottom || bottom.bottom < view.top || top.top > view.bottom) {
      menu.hidden = true;
      return;
    }
    menu.hidden = false;
    var b = box.getBoundingClientRect();
    var h = menu.offsetHeight;
    var w = menu.offsetWidth;
    // The anchors stay inside the text box. A unit that scrolled out of the box would
    // otherwise put the menu far from every unit that the user can see.
    var topY = Math.max(top.top, view.top);
    var bottomY = Math.min(bottom.bottom, view.bottom);
    var x = Math.max(0, Math.min(top.left - b.left, b.width - w));
    // The menu is about two lines tall. A tap on a unit under a menu button would send an
    // edit and not extend the selection. So the menu takes the first place that is on
    // the screen and covers no visible unit: above the selection, below it, above the
    // text box, below the text box. The text box places are far from the selection, and
    // they cover no unit at all.
    var spots = [
      topY - h - MENU_GAP,
      bottomY + MENU_GAP,
      view.top - h - MENU_GAP,
      view.bottom + MENU_GAP
    ];
    var shown = visibleUnits(root, view);
    var y = null;
    for (var s = 0; s < spots.length && y === null; s++) {
      var onScreen = spots[s] >= 0 && spots[s] + h <= window.innerHeight;
      if (onScreen && !covers(shown, b.left + x, spots[s], w, h)) y = spots[s];
    }
    if (y === null) y = spots[0] >= 0 ? spots[0] : spots[1];
    menu.style.left = x + "px";
    menu.style.top = (y - b.top) + "px";
  }

  // visibleUnits lists the rectangles of the units that show inside the text box.
  function visibleUnits(root, view) {
    var out = [];
    root.querySelectorAll(".transcript-unit").forEach(function (node) {
      Array.prototype.forEach.call(node.getClientRects(), function (r) {
        // Only the part inside the text box shows. The box clips the rest.
        var top = Math.max(r.top, view.top);
        var bottom = Math.min(r.bottom, view.bottom);
        if (bottom > top) out.push({ left: r.left, right: r.right, top: top, bottom: bottom });
      });
    });
    return out;
  }

  function covers(rects, x, y, w, h) {
    return rects.some(function (r) {
      return r.left < x + w && r.right > x && r.top < y + h && r.bottom > y;
    });
  }

  // placeMenus keeps every open menu at its selection after a scroll or a resize.
  function placeMenus() {
    document.querySelectorAll(".review").forEach(function (root) {
      var st = panels.get(root);
      if (st && st.sel && st.menu) placeMenu(root, st);
    });
  }

  // A scroll of .transcript-text does not bubble, so the listener captures it.
  document.addEventListener("scroll", placeMenus, true);
  window.addEventListener("resize", placeMenus);

  function reveal(st, i) {
    var u = st.units[i];
    if (u && u.node.scrollIntoView) u.node.scrollIntoView({ block: "nearest", inline: "nearest" });
    // The scroll event comes later. Place the menu for the new scroll position now.
    placeMenus();
  }

  // clearOthers drops the selection of every other panel. The page has one panel for
  // each recording, and the action groups of two panels would show at once.
  function clearOthers(root) {
    document.querySelectorAll(".review").forEach(function (other) {
      var ost = panels.get(other);
      if (other !== root && ost && ost.sel) clear(other, ost);
    });
  }

  function select(root, st, a, b) {
    // Only a touch selection clears the other panels. The mouse path of #63 stays as it was.
    if (lastTouch) clearOthers(root);
    st.anchor = a;
    st.sel = { lo: Math.min(a, b), hi: Math.max(a, b) };
    // Only a touch selection opens the menu.
    st.menu = lastTouch;
    paint(root, st);
  }

  function clear(root, st) {
    st.sel = null;
    st.menu = false;
    paint(root, st);
  }

  // act sends one edit or audition for the selection. The selection stays until the
  // edit succeeds, so a busy or failed request can be tried again.
  function act(root, st, action) {
    var r = range(st);
    if (!r || !(r.start < r.end)) return;
    if (action === "audition") {
      root.dispatchEvent(new CustomEvent("transcript:audition", { bubbles: true, detail: r }));
      return;
    }
    // One edit at a time: a second press while a request runs starts nothing.
    if (st.pending !== null) return;
    nextId += 1;
    st.pending = nextId;
    root.dispatchEvent(new CustomEvent("transcript:edit", {
      bubbles: true, detail: { id: nextId, action: action, start: r.start, end: r.end }
    }));
  }

  // review.js tells the result of each request it sends, with the id of the request.
  // Only the event with the id of the pending edit counts. The result of another
  // request, such as 接受 in the segment list, leaves the pending edit alone.
  document.addEventListener("review:sent", function (ev) {
    var root = ev.target;
    if (!root || !root.classList || !root.classList.contains("review")) return;
    var st = state(root);
    if (st.pending === null || !ev.detail || ev.detail.id !== st.pending) return;
    st.pending = null;
    if (ev.detail.ok) clear(root, st);
  });

  // --- Replace ---------------------------------------------------------------
  // 改字 opens one field for the selection. 保存 posts the server unit indices
  // (end is exclusive) and the text that the client showed as "old". A panel that is out
  // of date gets 409 from the server, and so no wrong text is replaced. The reply is the
  // new transcript, and render() draws it. The cut marks stay, because they come from
  // the EDL, which a replacement does not change.
  // On a phone the field is fixed at the bottom of the visual viewport, so the iOS
  // keyboard does not cover it.

  function joinServer(units) {
    var out = "";
    var prev = "";
    units.forEach(function (u) {
      if (!u.text) return;
      if (prev && joinGap(prev, u.text)) out += " ";
      out += u.text;
      prev = u.text;
    });
    return out;
  }

  function replaceParts(root) {
    var f = root.querySelector(".transcript-replace");
    return f && {
      field: f,
      input: f.querySelector(".transcript-replace-input"),
      all: f.querySelector(".transcript-replace-all"),
      save: f.querySelector(".transcript-replace-save"),
      status: f.querySelector(".transcript-replace-status")
    };
  }

  function replaceMessage(p, msg) {
    p.status.textContent = msg;
    p.status.hidden = !msg;
    // The message changes the height. A fixed field must keep its bottom edge on the screen.
    placeReplaces();
  }

  function openReplace(root, st) {
    var p = replaceParts(root);
    var first = st.sel && st.units[st.sel.lo];
    var last = st.sel && st.units[st.sel.hi];
    if (!p || !first || !last) return;
    var old = joinServer(st.server.slice(first.idx, last.idx + 1));
    st.rep = { lo: st.sel.lo, hi: st.sel.hi, start: first.idx, end: last.idx + 1, old: old, busy: false, menu: st.menu };
    p.input.value = old;
    p.all.checked = false;
    p.save.disabled = false;
    replaceMessage(p, "");
    // The menu would cover the field on a phone, and the selection stays painted.
    st.menu = false;
    p.field.hidden = false;
    placeReplace(root, st);
    // The menu has aria-hidden. The focus must leave it for the input.
    p.input.focus({ preventScroll: true });
    p.input.select();
    paint(root, st);
  }

  // closeReplace closes the field. With backToMenu (取消 and Escape), the selection stays
  // and a touch selection gets its menu back. Any other close comes from a new or a cleared
  // selection, and select() or clear() has set the menu for it already.
  function closeReplace(root, st, backToMenu) {
    if (!st.rep) return;
    var menu = st.rep.menu;
    st.rep = null;
    var p = replaceParts(root);
    if (!p) return;
    p.field.hidden = true;
    p.field.classList.remove("transcript-replace-fixed");
    p.field.style.top = p.field.style.left = p.field.style.width = "";
    // A focus that was in the field goes back to the text, so the keyboard shortcuts work.
    if (p.field.contains(document.activeElement)) {
      var text = root.querySelector(".transcript-text");
      if (text) text.focus({ preventScroll: true });
    }
    if (backToMenu && st.sel) {
      st.menu = menu;
      paint(root, st);
    }
  }

  // placeReplace puts the field at the bottom of the visual viewport on a phone. Without
  // visualViewport, or on a wide screen, the field stays in the page flow.
  var PHONE = window.matchMedia ? window.matchMedia("(max-width: 40rem)") : null;

  function placeReplace(root, st) {
    var p = replaceParts(root);
    if (!p || !st.rep) return;
    var vv = window.visualViewport;
    if (!vv || !PHONE || !PHONE.matches) {
      p.field.classList.remove("transcript-replace-fixed");
      p.field.style.top = p.field.style.left = p.field.style.width = "";
      return;
    }
    p.field.classList.add("transcript-replace-fixed");
    p.field.style.width = vv.width + "px";
    p.field.style.left = vv.offsetLeft + "px";
    p.field.style.top = Math.max(vv.offsetTop, vv.offsetTop + vv.height - p.field.offsetHeight) + "px";
  }

  function placeReplaces() {
    document.querySelectorAll(".review").forEach(function (root) {
      var st = panels.get(root);
      if (st && st.rep) placeReplace(root, st);
    });
  }

  if (window.visualViewport) {
    window.visualViewport.addEventListener("resize", placeReplaces);
    window.visualViewport.addEventListener("scroll", placeReplaces);
  }
  window.addEventListener("resize", placeReplaces);

  function saveReplace(root, st) {
    var rep = st.rep;
    var p = replaceParts(root);
    if (!rep || !p || rep.busy) return;
    var text = p.input.value;
    if (!text.trim()) {
      replaceMessage(p, "请输入文字。");
      p.input.focus({ preventScroll: true });
      return;
    }
    rep.busy = true;
    p.save.disabled = true;
    replaceMessage(p, "");
    fetch(root.dataset.replace, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify({ start: rep.start, end: rep.end, text: text, all: p.all.checked, old: rep.old })
    }).then(function (r) {
      if (r.ok) {
        return r.json().then(function (data) {
          // The server saved the text. Draw it even when the selection changed meanwhile,
          // so the panel never shows the old text next to the stored new text.
          render(root, st, data);
        });
      }
      // The server sends its reason as plain text. A 404 holds JSON with another reason.
      return r.text().then(function (t) {
        var msg = t.trim();
        if (r.status === 404 || msg.charAt(0) === "{") msg = "这段录音没有识别文本。";
        throw new Error(msg || "无法保存");
      });
    }).catch(function (err) {
      if (st.rep !== rep) return;
      rep.busy = false;
      p.save.disabled = false;
      replaceMessage(p, err instanceof TypeError ? "无法保存,请检查网络。" : err.message);
    });
  }

  document.addEventListener("keydown", function (ev) {
    var t = ev.target;
    var inField = t.closest && t.closest(".transcript-replace");
    if (ev.key === "Escape") {
      // Escape closes the field of the panel that has the focus, or any open field.
      document.querySelectorAll(".review").forEach(function (root) {
        var st = panels.get(root);
        if (st && st.rep) closeReplace(root, st, true);
      });
      return;
    }
    if (ev.key === "Enter" && inField && t.tagName === "INPUT" && t.type === "text" && !ev.isComposing) {
      var root = t.closest(".review");
      ev.preventDefault();
      if (root) saveReplace(root, state(root));
    }
  });

  // --- Touch -----------------------------------------------------------------
  // A finger never drags a selection: a vertical move is a scroll. A long press on a
  // unit starts a selection there. While a selection exists, a tap on a unit sets the
  // other end, or moves the nearer end when the tap is inside the selection. A tap
  // outside the transcript clears the selection. A pen counts as a finger.
  // After a touch the browser also sends a click. The click handler below reads
  // lastTouch, the type of the last pointer, to tell a tap from a mouse click.
  var LONG_PRESS_MS = 400;
  var MOVE_PX = 10;
  var lastTouch = false;
  var hold = null;
  var tap = null; // a touch press that has not moved more than MOVE_PX yet

  function isTouch(ev) {
    return ev.pointerType === "touch" || ev.pointerType === "pen";
  }

  function cancelHold() {
    if (hold) clearTimeout(hold.timer);
    hold = null;
  }

  // touchEnd handles a tap on unit idx while a selection exists.
  function touchEnd(root, st, idx) {
    var sel = st.sel;
    if (idx >= sel.lo && idx <= sel.hi) {
      if (idx - sel.lo <= sel.hi - idx) {
        st.anchor = sel.hi;
        sel.lo = idx;
      } else {
        st.anchor = sel.lo;
        sel.hi = idx;
      }
      paint(root, st);
    } else {
      select(root, st, st.anchor === undefined ? sel.lo : st.anchor, idx);
    }
    reveal(st, idx);
  }

  // A tap outside the transcript clears the selection of every panel. pointerup finds
  // the tap, not click: iOS Safari sends no click for a tap on an element that is not
  // clickable, such as plain text or the page background.
  function clearOutside(target) {
    document.querySelectorAll(".review").forEach(function (root) {
      var st = panels.get(root);
      var box = root.querySelector(".transcript");
      if (st && st.sel && box && !box.contains(target)) clear(root, st);
    });
  }

  document.addEventListener("contextmenu", function (ev) {
    if (ev.target.closest && ev.target.closest(".transcript-unit")) ev.preventDefault();
  });

  document.addEventListener("keydown", function () { lastTouch = false; }, true);

  var DRAG_PX = 3;
  var press = null;

  document.addEventListener("pointerdown", function (ev) {
    press = null;
    cancelHold();
    lastTouch = isTouch(ev);
    tap = lastTouch ? { x: ev.clientX, y: ev.clientY } : null;
    if (ev.button !== 0 || !ev.target.closest) return;
    var root = ev.target.closest(".review");
    if (!root) return;
    var st = state(root);
    var i = indexOf(st, ev.target);
    // A new press ends the guard of the last long press, if its click never came.
    st.noClick = false;
    if (lastTouch) {
      if (i < 0) return;
      hold = { st: st, x: ev.clientX, y: ev.clientY, timer: setTimeout(function () {
        hold = null;
        select(root, st, i, i);
        reveal(st, i);
        // The click after the long press must not seek.
        st.noClick = true;
      }, LONG_PRESS_MS) };
      return;
    }
    if (i < 0 || ev.shiftKey) return;
    press = { root: root, st: st, from: i, x: ev.clientX, y: ev.clientY, dragged: false };
  }, true);

  document.addEventListener("pointermove", function (ev) {
    // Only a finger can move a touch press. After a scroll, a browser may send a mouse
    // move at the last mouse position, far from the finger. That move must not cancel the
    // long press.
    if (isTouch(ev)) {
      if (hold && Math.hypot(ev.clientX - hold.x, ev.clientY - hold.y) > MOVE_PX) cancelHold();
      if (tap && Math.hypot(ev.clientX - tap.x, ev.clientY - tap.y) > MOVE_PX) tap = null;
    }
    if (!press) return;
    var over = document.elementFromPoint(ev.clientX, ev.clientY);
    var i = indexOf(press.st, over);
    if (i >= 0 && i !== press.from) press.dragged = true;
    if (press.dragged && i >= 0) select(press.root, press.st, press.from, i);
  }, true);

  document.addEventListener("pointercancel", function () {
    cancelHold();
    tap = null;
  }, true);

  document.addEventListener("pointerup", function (ev) {
    cancelHold();
    var tapped = tap && isTouch(ev);
    tap = null;
    if (tapped && ev.target.closest) clearOutside(ev.target);
    var box = isTouch(ev) && ev.target.closest ? ev.target.closest(".review") : null;
    var held = box && panels.get(box);
    // The click comes right after the pointer goes up. Keep the flag for a short time.
    if (held && held.noClick) setTimeout(function () { held.noClick = false; }, 500);
    var p = press;
    press = null;
    if (!p || !p.dragged) return;
    // The click that follows a drag must not seek.
    p.st.noClick = true;
    setTimeout(function () { p.st.noClick = false; }, 0);
    var text = p.root.querySelector(".transcript-text");
    if (text) text.focus({ preventScroll: true });
  }, true);

  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Delete" && ev.key !== "Backspace") return;
    var t = ev.target;
    var text = t.closest && t.closest(".transcript-text");
    var root = text && text.closest(".review");
    if (!root) return;
    var st = state(root);
    if (!st.sel) return;
    ev.preventDefault();
    act(root, st, "cut");
  });

  document.addEventListener("click", function (ev) {
    var t = ev.target;
    if (!t.closest) return;
    var root = t.closest(".review");
    if (!root) return;
    var st = state(root);
    var unit = t.closest(".transcript-unit");
    if (unit) {
      var idx = indexOf(st, unit);
      if (idx < 0 || st.noClick) return;
      if (lastTouch && st.sel) return touchEnd(root, st, idx);
      if (ev.shiftKey) {
        select(root, st, st.anchor === undefined ? idx : st.anchor, idx);
        var text = root.querySelector(".transcript-text");
        if (text) text.focus({ preventScroll: true });
        return;
      }
      st.anchor = idx;
      if (st.sel) clear(root, st);
      unit.dispatchEvent(new CustomEvent("transcript:seek", { bubbles: true, detail: { time: st.units[idx].start } }));
      return;
    }
    // A button of the menu names its action in data-act. A later action goes in the same way.
    var menuBtn = t.closest(".transcript-menu [data-act]");
    if (menuBtn) {
      var what = menuBtn.dataset.act;
      // The menu has aria-hidden. A button in it must not keep the focus, or the browser
      // ignores aria-hidden and a screen reader announces two action groups.
      var field = root.querySelector(".transcript-text");
      if (field) field.focus({ preventScroll: true });
      if (what === "replace") return openReplace(root, st);
      return what === "cancel" ? clear(root, st) : act(root, st, what);
    }
    if (t.closest(".transcript-replace-selected")) return openReplace(root, st);
    if (t.closest(".transcript-replace-save")) return saveReplace(root, st);
    if (t.closest(".transcript-replace-cancel")) return closeReplace(root, st, true);
    if (t.closest(".transcript-cut-selected")) return act(root, st, "cut");
    if (t.closest(".transcript-restore-selected")) return act(root, st, "restore");
    if (t.closest(".transcript-audition-selected")) return act(root, st, "audition");
    if (t.closest(".transcript-cancel")) return clear(root, st);
    if (!t.closest(".transcript-use") || !st.text) return;
    // The textarea holds the live script, also edits that are not saved.
    var box = document.getElementById("script");
    if (!box) return;
    if (box.value.trim() !== "" && !window.confirm("用识别文本替换当前脚本?")) return;
    box.value = st.text;
    if (box.form && box.form.requestSubmit) box.form.requestSubmit();
    else if (box.form) box.form.submit();
  });
})();

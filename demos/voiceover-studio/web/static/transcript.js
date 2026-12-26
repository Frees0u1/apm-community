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

  // Characters that run together with no space: CJK text and full-width punctuation.
  // The rule matches JoinText in internal/align/join.go.
  var CJK_SIDE = /[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uac00-\ud7af\u3000-\u303f\uff00-\uffef\u2018-\u201d\u2026]/;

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
    st.text = "";
    st.sel = null;
    st.anchor = undefined;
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
    var prev = "";
    data.units.forEach(function (u) {
      if (!u.text) return;
      if (prev && !(CJK_SIDE.test(prev.slice(-1)) && CJK_SIDE.test(u.text.charAt(0)))) {
        p.text.appendChild(document.createTextNode(" "));
      }
      var node = el("button", u.text, "transcript-unit");
      node.type = "button";
      node.title = u.start.toFixed(2) + " s";
      p.text.appendChild(node);
      st.units.push({ node: node, start: u.start, end: u.end });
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
    st.units.forEach(function (u, i) {
      u.node.classList.toggle("transcript-selected", !!st.sel && i >= st.sel.lo && i <= st.sel.hi);
    });
    var bar = root.querySelector(".transcript-actions");
    if (!bar) return;
    bar.hidden = !r;
    if (r) bar.querySelector(".transcript-range").textContent = r.start.toFixed(2) + " - " + r.end.toFixed(2) + " 秒";
    // On a phone the bar is fixed at the bottom. The page keeps room for it while it shows.
    // The height comes from the bar that shows, which may be the bar of another panel.
    var open = document.querySelector(".transcript-actions:not([hidden])");
    var html = document.documentElement;
    html.classList.toggle("transcript-bar-open", !!open);
    if (open) html.style.setProperty("--transcript-bar-h", open.offsetHeight + "px");
  }

  // reveal scrolls one unit into view. scroll-padding-bottom keeps it above the fixed bar.
  function reveal(st, i) {
    var u = st.units[i];
    if (u && u.node.scrollIntoView) u.node.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  // clearOthers drops the selection of every other panel. The page has one panel for
  // each recording, and the fixed bars of two panels would sit on top of each other.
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
    paint(root, st);
  }

  function clear(root, st) {
    st.sel = null;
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
    if (hold && Math.hypot(ev.clientX - hold.x, ev.clientY - hold.y) > MOVE_PX) cancelHold();
    if (tap && Math.hypot(ev.clientX - tap.x, ev.clientY - tap.y) > MOVE_PX) tap = null;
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

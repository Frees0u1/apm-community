// Transcript: shows the text that the speech stage recognized for one recording.
// A unit inside an applied cut has a strike-through. A click on a unit asks the
// preview to move to its time. The button "用作脚本" stores the text as the script.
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
      st = { stale: true, loading: false, units: [], text: "", removed: [] };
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

  function mark(st) {
    st.units.forEach(function (u) {
      var mid = (u.start + u.end) / 2;
      var cut = st.removed.some(function (r) { return mid >= r.start && mid < r.end; });
      u.node.classList.toggle("transcript-cut", cut);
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
      showNote(root, st, "还没有找到停顿,所以没有识别文本。");
      return;
    }
    st.removed = removed(ev.detail);
    mark(st);
    if (st.stale) load(root);
  });

  document.addEventListener("click", function (ev) {
    var t = ev.target;
    if (!t.closest) return;
    var root = t.closest(".review");
    if (!root) return;
    var st = state(root);
    var unit = t.closest(".transcript-unit");
    if (unit) {
      var hit = st.units.filter(function (u) { return u.node === unit; })[0];
      if (hit) {
        unit.dispatchEvent(new CustomEvent("transcript:seek", { bubbles: true, detail: { time: hit.start } }));
      }
      return;
    }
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

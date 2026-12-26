// Review: shows the waveform of one recording with its EDL segments as regions.
// The user accepts or rejects each segment and marks a selected range as a manual cut.
// The page can replace the recording list after an upload, so one handler on the
// document serves every panel. State for a panel lives in a WeakMap, so a panel that
// htmx removes takes its state with it.
//
// Server text is shown with textContent only: no HTML from the server is parsed.
// A request sends start and end exactly as parsed from the last EDL reply. It never
// sends the times of a wavesurfer region, which can be rounded, except the range of
// a new manual cut.
(function () {
  "use strict";

  var panels = new WeakMap();
  var SEG_PREFIX = "seg-";

  function fmt(seconds) {
    var s = Math.max(0, seconds);
    var m = Math.floor(s / 60);
    return m + ":" + (s - m * 60).toFixed(2).padStart(5, "0");
  }

  function el(tag, text, cls) {
    var e = document.createElement(tag);
    if (text !== undefined) e.textContent = text;
    if (cls) e.className = cls;
    return e;
  }

  // The kind of a segment decides its color and its label.
  function kindOf(seg) {
    if (seg.decision === "rejected") return "rejected";
    if (seg.reason === "manual") return "manual";
    if (seg.decision === "accepted") return seg.action === "shorten" ? "shorten" : "cut";
    if (seg.suggestion) return "suggestion";
    return seg.action === "shorten" ? "shorten" : "cut";
  }

  var KIND_LABEL = {
    cut: "剪掉",
    shorten: "缩短的停顿",
    suggestion: "建议",
    rejected: "已拒绝",
    manual: "手动剪切"
  };

  var DECISION_LABEL = {
    accepted: "已接受",
    rejected: "已拒绝"
  };

  // The colors come from style.css: the legend swatches carry them.
  function kindColor(root, kind) {
    var sw = root.querySelector(".review-kind-" + kind);
    return sw ? getComputedStyle(sw).getPropertyValue("--kind").trim() : "";
  }

  function setStatus(root, msg, isError) {
    var s = root.querySelector(".review-status");
    s.textContent = msg;
    s.dataset.state = isError ? "error" : "idle";
  }

  function readError(r) {
    return r.text().then(function (t) { return t.trim() || "请求失败"; });
  }

  function drawRegions(root, st) {
    st.drawing = true;
    st.regions.getRegions().forEach(function (r) {
      if (r.id.indexOf(SEG_PREFIX) === 0) r.remove();
    });
    st.edl.segments.forEach(function (seg, i) {
      st.regions.addRegion({
        id: SEG_PREFIX + i,
        start: seg.start,
        end: seg.end,
        color: kindColor(root, kindOf(seg)),
        drag: false,
        resize: false
      });
    });
    st.drawing = false;
  }

  function drawList(root, st) {
    var list = root.querySelector(".review-list");
    list.replaceChildren();
    st.edl.segments.forEach(function (seg, i) {
      var kind = kindOf(seg);
      var li = el("li");
      li.dataset.index = String(i);
      li.dataset.decision = seg.decision || "";
      var swatch = el("span", undefined, "review-swatch review-kind-" + kind);
      swatch.title = KIND_LABEL[kind];
      li.appendChild(swatch);
      var what = seg.action === "shorten" ? "缩短到 " + seg.keep.toFixed(2) + " 秒" : "剪掉";
      var text = fmt(seg.start) + " - " + fmt(seg.end) + " " + KIND_LABEL[kind] + ":" +
        what + "(" + seg.reason + ")";
      if (seg.decision) text += "," + (DECISION_LABEL[seg.decision] || seg.decision);
      li.appendChild(el("span", text, "review-text"));
      var accept = el("button", "接受", "review-accept");
      accept.type = "button";
      var reject = el("button", "拒绝", "review-reject");
      reject.type = "button";
      var around = el("button", "试听前后", "review-around");
      around.type = "button";
      li.appendChild(accept);
      li.appendChild(reject);
      li.appendChild(around);
      list.appendChild(li);
    });
    root.querySelector(".review-empty").hidden = st.edl.segments.length > 0;
  }

  function show(root, st, edl) {
    st.edl = edl;
    root.querySelector(".review-hint").hidden = true;
    // Before the audio is decoded there is no waveform, and a region would clamp to
    // 0-0. The ready handler of the waveform draws the regions then.
    if (st.ws && st.ws.getDuration() > 0) drawRegions(root, st);
    drawList(root, st);
    // preview.js listens. It replaces its cuts from this EDL at once.
    root.dispatchEvent(new CustomEvent("review:edl", { bubbles: true, detail: edl }));
  }

  // clearSelection removes the drag selection. Only the seg regions stay.
  function clearSelection(st) {
    st.regions.getRegions().forEach(function (r) {
      if (r.id.indexOf(SEG_PREFIX) !== 0) r.remove();
    });
  }

  // loadEDL gets edl.json. A 404 means that no detection ran yet.
  function loadEDL(root) {
    var st = panels.get(root);
    return fetch(root.dataset.edl, { headers: { Accept: "application/json" } }).then(function (r) {
      if (r.status === 404) {
        st.edl = null;
        root.querySelector(".review-hint").hidden = false;
        root.querySelector(".review-list").replaceChildren();
        root.querySelector(".review-empty").hidden = true;
        st.regions.getRegions().forEach(function (reg) { reg.remove(); });
        root.dispatchEvent(new CustomEvent("review:edl", { bubbles: true, detail: null }));
        return;
      }
      if (!r.ok) {
        return readError(r).then(function (t) { throw new Error(t); });
      }
      return r.json().then(function (edl) { show(root, st, edl); });
    }).catch(function (err) {
      setStatus(root, err.message, true);
    });
  }

  // send posts one JSON request. It redraws from the reply. On a 409 it shows the
  // server message and loads the EDL again. It never retries.
  // At the end it sends "review:sent" on the root with {ok, id}, so a caller such as
  // transcript.js can keep its state when the request did not succeed. The id is the
  // one that the caller gave (undefined for the buttons of the segment list). A caller
  // acts only on the event with its own id: a request that send() drops because it is
  // busy sends its own event at once, and it must not end the request that runs.
  function send(root, url, body, isCut, id) {
    var st = panels.get(root);
    var ok = false;
    if (st.busy) {
      root.dispatchEvent(new CustomEvent("review:sent", { bubbles: true, detail: { ok: false, id: id } }));
      return;
    }
    st.busy = true;
    root.classList.add("review-busy");
    setStatus(root, "正在保存", false);
    fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body)
    }).then(function (r) {
      if (r.ok) {
        return r.json().then(function (edl) {
          show(root, st, edl);
          ok = true;
          // The new manual cut is in the reply, so the selection has done its job.
          if (isCut) clearSelection(st);
          setStatus(root, "已保存", false);
        });
      }
      return readError(r).then(function (msg) {
        if (r.status === 409) {
          return loadEDL(root).then(function () { setStatus(root, msg, true); });
        }
        setStatus(root, msg, true);
      });
    }).catch(function (err) {
      setStatus(root, err.message, true);
    }).then(function () {
      st.busy = false;
      root.classList.remove("review-busy");
      root.dispatchEvent(new CustomEvent("review:sent", { bubbles: true, detail: { ok: ok, id: id } }));
    });
  }

  // transcript.js asks for a cut or a restore of a range of units. The server snaps
  // the edges to silence. The waveform drag selection stays as it is.
  document.addEventListener("transcript:edit", function (ev) {
    var root = ev.target.closest && ev.target.closest(".review");
    var st = root && panels.get(root);
    var d = ev.detail;
    var url = root && (d && d.action === "restore" ? root.dataset.restore : root.dataset.cut);
    if (!st || !st.edl || !url || !d || !(d.start < d.end)) {
      if (root) {
        root.dispatchEvent(new CustomEvent("review:sent", {
          bubbles: true, detail: { ok: false, id: d && d.id }
        }));
      }
      return;
    }
    send(root, url, { start: d.start, end: d.end, snap: true }, false, d.id);
  });

  function currentSelection(st) {
    var sel = null;
    st.regions.getRegions().forEach(function (r) {
      if (r.id.indexOf(SEG_PREFIX) !== 0) sel = r;
    });
    return sel;
  }

  // open creates the waveform once for a panel, then loads the EDL.
  function open(root) {
    if (panels.has(root)) return loadEDL(root);
    var body = root.querySelector(".review-body");
    body.hidden = false;
    var regions = WaveSurfer.Regions.create();
    var st = { regions: regions, ws: null, edl: null, busy: false, drawing: false };
    panels.set(root, st);
    // preview.js reads the audio one time and decodes it. The waveform gets the
    // samples of that buffer, so wavesurfer makes no request of its own.
    root.addEventListener("preview:decoded", function (ev) {
      drawWave(root, st, ev.detail);
    });
    // The event starts the load in preview.js. The listener above is ready first.
    root.dispatchEvent(new CustomEvent("review:open", { bubbles: true }));
    return loadEDL(root);
  }

  // drawWave makes the waveform from decoded samples. It has no url, so the media
  // element of wavesurfer has no source and sends no request.
  function drawWave(root, st, decoded) {
    if (st.ws) return; // one decode for each panel, so one waveform
    var ws = WaveSurfer.create({
      container: root.querySelector(".review-wave"),
      peaks: decoded.peaks,
      duration: decoded.duration,
      height: 96,
      waveColor: "#7a869a",
      progressColor: "#7a869a",
      cursorWidth: 0,
      interact: false,
      plugins: [st.regions]
    });
    st.ws = ws;
    // Regions need the duration of the audio, so draw them when the waveform is ready.
    ws.on("ready", function () {
      if (st.edl) drawRegions(root, st);
    });
    ws.on("error", function (err) {
      setStatus(root, "无法加载波形:" + (err && err.message ? err.message : "出错"), true);
    });
    // A drag on the waveform makes one selection. A new drag replaces the old one.
    st.regions.enableDragSelection({ color: "rgba(37, 99, 235, 0.25)" }, DRAG_PX);
    st.regions.on("region-created", function (region) {
      if (st.drawing || region.id.indexOf(SEG_PREFIX) === 0) return;
      // A new selection means a drag, whatever the pointer did after it.
      if (press) press.dragged = true;
      st.regions.getRegions().forEach(function (r) {
        if (r !== region && r.id.indexOf(SEG_PREFIX) !== 0) r.remove();
      });
    });
  }

  // A press that never moves more than DRAG_PX is a click: it seeks. Any move beyond
  // DRAG_PX is a drag, even when the pointer comes back: the regions plugin makes the
  // selection, and no seek happens. The test is the one of the plugin: it starts a
  // drag at the first move with |dx| > DRAG_PX or |dy| > DRAG_PX from the press.
  var DRAG_PX = 3;
  var press = null;

  document.addEventListener("pointerdown", function (ev) {
    var wave = ev.target.closest && ev.target.closest(".review-wave");
    press = wave ? { wave: wave, x: ev.clientX, y: ev.clientY, dragged: false } : null;
  }, true);

  document.addEventListener("pointermove", function (ev) {
    if (press && (Math.abs(ev.clientX - press.x) > DRAG_PX || Math.abs(ev.clientY - press.y) > DRAG_PX)) {
      press.dragged = true;
    }
  }, true);

  document.addEventListener("pointerup", function (ev) {
    var p = press;
    press = null;
    if (!p || ev.button !== 0 || p.dragged) return;
    var root = p.wave.closest(".review");
    var st = root && panels.get(root);
    if (!st || !st.edl) return;
    var box = p.wave.getBoundingClientRect();
    if (!(box.width > 0)) return;
    var rel = Math.min(1, Math.max(0, (ev.clientX - box.left) / box.width));
    root.dispatchEvent(new CustomEvent("review:seek", {
      bubbles: true, detail: { time: rel * st.edl.source_duration }
    }));
  }, true);

  document.addEventListener("click", function (ev) {
    var t = ev.target;
    if (!t.closest) return;
    var root = t.closest(".review");
    if (!root) return;
    if (t.closest(".review-open")) {
      open(root);
      return;
    }
    var st = panels.get(root);
    if (!st) return;
    if (t.closest(".review-cut")) {
      var sel = currentSelection(st);
      if (!sel) {
        setStatus(root, "请先在波形上拖动,选出一段范围", true);
        return;
      }
      // The browser duration can be a little longer than source_duration, and the
      // server refuses a range outside the recording. Clamp to the EDL first.
      var start = Math.max(0, sel.start);
      var end = st.edl ? Math.min(st.edl.source_duration, sel.end) : sel.end;
      if (!st.edl || !(start < end)) {
        setStatus(root, "所选范围超出了录音", true);
        return;
      }
      send(root, root.dataset.cut, { start: start, end: end }, true);
      return;
    }
    var row = t.closest(".review-list li");
    var decision = t.closest(".review-accept") ? "accepted" : t.closest(".review-reject") ? "rejected" : "";
    if (!row || !decision || !st.edl) return;
    var i = Number(row.dataset.index);
    var seg = st.edl.segments[i];
    if (!seg) return;
    send(root, root.dataset.decision, { index: i, start: seg.start, end: seg.end, decision: decision });
  });

  // A finished detection replaces edl.json. The panel of that recording opens or reloads.
  document.addEventListener("pauses:done", function (ev) {
    var li = ev.target.closest && ev.target.closest("li");
    var root = li && li.querySelector(".review");
    if (root) open(root);
  });
})();

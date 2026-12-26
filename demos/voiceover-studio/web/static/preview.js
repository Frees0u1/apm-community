// Preview: plays the recording as the EDL would cut it, with no render and no
// request for each change. The page reads the preview route one time for each panel,
// when review.js opens the panel (event "review:open"). It shows the progress, then
// decodes the audio, then sends "preview:decoded" with the samples for the waveform.
// After that, playback and seeking read only memory.
//
// The EDL comes from the "review:edl" event that review.js sends on the panel root.
// This file never reads an EDL from the server.
//
// removed(), buildMap(), toOutput() and toSource() copy the Go rules line by line:
//   removed    = edl.EDL.Removed         (internal/edl/edl.go)
//   buildMap   = edl.NewTimeMap + Kept   (internal/edl/timemap.go)
//   toOutput   = edl.TimeMap.ToOutput
//   toSource   = edl.TimeMap.ToSource
// Change the Go code and this file together.
//
// Playback uses the audio clock. Each kept interval is one buffer source with its
// own gain node. All of them are scheduled in one pass, so no join depends on a timer.
(function () {
  "use strict";

  var DEFAULT_CROSSFADE_MS = 20;
  var AROUND_SECONDS = 2;
  var AUDITION_SECONDS = 1;
  var PEAK_BUCKETS = 8000; // points for each channel of the waveform

  var panels = new WeakMap();
  var ctx = null; // one AudioContext for the page. A click handler creates it.
  var active = null; // the panel that plays now

  function fmt(seconds) {
    var s = Math.max(0, seconds);
    var m = Math.floor(s / 60);
    return m + ":" + (s - m * 60).toFixed(2).padStart(5, "0");
  }

  function crossfadeSeconds() {
    var main = document.querySelector("main");
    var ms = main ? Number(main.dataset.crossfadeMs) : NaN;
    return (ms > 0 ? ms : DEFAULT_CROSSFADE_MS) / 1000;
  }

  // removed: the source intervals that the EDL takes out. Same rule as EDL.Removed.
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

  // buildMap: NewTimeMap (clamp, sort, merge) and Kept (the gaps between the cuts).
  function buildMap(source, intervals) {
    var iv = [];
    intervals.forEach(function (r) {
      var start = r.start < 0 ? 0 : r.start;
      var end = r.end > source ? source : r.end;
      if (start < end) iv.push({ start: start, end: end });
    });
    iv.sort(function (a, b) { return a.start - b.start; });
    var merged = [];
    iv.forEach(function (r) {
      var n = merged.length;
      if (n > 0 && r.start <= merged[n - 1].end) {
        if (r.end > merged[n - 1].end) merged[n - 1].end = r.end;
        return;
      }
      merged.push(r);
    });
    var kept = [];
    var pos = 0;
    var total = 0;
    merged.forEach(function (r) {
      if (r.start > pos) kept.push({ start: pos, end: r.start });
      pos = r.end;
      total += r.end - r.start;
    });
    if (pos < source) kept.push({ start: pos, end: source });
    return { source: source, removed: merged, kept: kept, duration: source - total };
  }

  // toOutput: TimeMap.ToOutput. A source time inside a cut maps to the point of the cut.
  function toOutput(map, src) {
    if (src < 0) src = 0;
    if (src > map.source) src = map.source;
    var gone = 0;
    for (var i = 0; i < map.removed.length; i++) {
      var r = map.removed[i];
      if (src <= r.start) break;
      if (src < r.end) return r.start - gone;
      gone += r.end - r.start;
    }
    return src - gone;
  }

  // toSource: TimeMap.ToSource. An output time at a cut maps to the source time after it.
  function toSource(map, out) {
    if (out < 0) out = 0;
    if (out > map.duration) out = map.duration;
    var gone = 0;
    for (var i = 0; i < map.removed.length; i++) {
      var r = map.removed[i];
      if (out < r.start - gone) break;
      gone += r.end - r.start;
    }
    return out + gone;
  }

  // loadSource is the only network read of this file. It gets the preview route
  // once, reads the body in chunks, and reports each step through the callbacks.
  function loadSource(url, onBytes, onDecode) {
    return fetch(url).then(function (r) {
      if (!r.ok) throw new Error("无法加载音频");
      var total = Number(r.headers.get("Content-Length")) || 0;
      if (!r.body || !r.body.getReader) return r.arrayBuffer();
      var reader = r.body.getReader();
      var chunks = [];
      var got = 0;
      function pump() {
        return reader.read().then(function (x) {
          if (x.done) return null;
          chunks.push(x.value);
          got += x.value.length;
          onBytes(got, total);
          return pump();
        });
      }
      return pump().then(function () {
        var all = new Uint8Array(got);
        var at = 0;
        chunks.forEach(function (c) {
          all.set(c, at);
          at += c.length;
        });
        return all.buffer;
      });
    }).then(function (data) {
      onDecode();
      return ctx.decodeAudioData(data);
    });
  }

  function state(root) {
    var st = panels.get(root);
    if (!st) {
      st = {
        root: root, buffer: null, loading: null, map: null, edl: null,
        mode: "cleaned", playing: false, auditioning: false, scrub: null,
        pos: 0, from: 0, end: 0, t0: 0, nodes: [], raf: 0
      };
      panels.set(root, st);
    }
    return st;
  }

  function status(st, msg, isError) {
    var s = st.root.querySelector(".preview-status");
    if (!s) return;
    s.textContent = msg;
    s.dataset.state = isError ? "error" : "idle";
    var retry = st.root.querySelector(".preview-retry");
    if (retry) retry.hidden = !isError || !st.retryable;
  }

  function megabytes(n) {
    return (n / 1048576).toFixed(1) + " MB";
  }

  function duration(st) {
    if (!st.map) return 0;
    return st.mode === "source" ? st.map.source : st.map.duration;
  }

  function position(st) {
    if (!st.playing) return st.pos;
    return Math.min(st.end, st.from + (ctx.currentTime - st.t0));
  }

  // The source time of a position in the current mode. The playhead needs it.
  function sourceAt(st, pos) {
    if (!st.map) return 0;
    return st.mode === "source" ? pos : toSource(st.map, pos);
  }

  function draw(st) {
    var pos = st.scrub !== null ? st.scrub : position(st);
    var total = duration(st);
    var out = st.root.querySelector(".preview-pos");
    if (out) out.textContent = fmt(pos) + " / " + fmt(total);
    var bar = st.root.querySelector(".preview-seek");
    if (bar) {
      bar.disabled = !st.map;
      bar.max = String(total);
      // While the user drags the bar, the bar is the source of the value.
      if (st.scrub === null) bar.value = String(pos);
      bar.setAttribute("aria-valuetext", fmt(pos) + " / " + fmt(total));
    }
    var head = st.root.querySelector(".review-playhead");
    if (head) {
      head.hidden = !st.map || !(st.map.source > 0);
      if (!head.hidden) {
        head.style.left = (100 * Math.min(1, Math.max(0, sourceAt(st, pos) / st.map.source))) + "%";
      }
    }
    var play = st.root.querySelector(".preview-play");
    if (play) play.textContent = st.playing ? "停止" : "播放";
    st.root.querySelectorAll(".preview-mode").forEach(function (b) {
      b.setAttribute("aria-pressed", b.dataset.mode === st.mode ? "true" : "false");
    });
  }

  function stopNodes(st) {
    // A hard stop in the middle of the wave makes a click. Each piece fades to 0
    // over the crossfade time first, and its nodes disconnect when it ends.
    var now = ctx ? ctx.currentTime : 0;
    var xf = crossfadeSeconds();
    st.nodes.forEach(function (n) {
      n.src.onended = function () {
        n.src.disconnect();
        n.gain.disconnect();
      };
      try {
        n.gain.gain.cancelScheduledValues(now);
        n.gain.gain.setValueAtTime(n.gain.gain.value, now);
        n.gain.gain.linearRampToValueAtTime(0, now + xf);
        n.src.stop(now + xf);
      } catch (e) { /* the node already ended */ }
    });
    st.nodes = [];
    if (st.raf) cancelAnimationFrame(st.raf);
    st.raf = 0;
  }

  function stop(st) {
    if (st.playing) st.pos = position(st);
    stopNodes(st);
    st.playing = false;
    st.auditioning = false;
    if (active === st) active = null;
    draw(st);
  }

  // pieces lists the parts of the buffer that play between from and to, in the time
  // of the current mode. rel is the delay from the start of playback.
  function pieces(st, from, to) {
    if (st.mode === "source") {
      return [{ offset: from, dur: to - from, rel: 0 }];
    }
    var out = [];
    var at = 0;
    st.map.kept.forEach(function (iv) {
      var len = iv.end - iv.start;
      var a = Math.max(at, from);
      var b = Math.min(at + len, to);
      if (b > a) out.push({ offset: iv.start + (a - at), dur: b - a, rel: a - from });
      at += len;
    });
    return out;
  }

  function tick(st) {
    draw(st);
    if (!st.playing) return;
    if (ctx.currentTime >= st.t0 + (st.end - st.from)) {
      st.pos = st.end >= duration(st) - 0.001 ? 0 : st.end;
      stopNodes(st);
      st.playing = false;
      st.auditioning = false;
      if (active === st) active = null;
      draw(st);
      return;
    }
    st.raf = requestAnimationFrame(function () { tick(st); });
  }

  // start schedules every piece in one pass on the audio clock. Each piece has a
  // linear gain ramp at both edges, as long as render.crossfade_ms.
  function start(st, from, to) {
    if (active && active !== st) stop(active);
    stopNodes(st);
    var xf = crossfadeSeconds();
    st.from = from;
    st.end = to;
    st.t0 = ctx.currentTime + 0.05;
    pieces(st, from, to).forEach(function (p) {
      var src = ctx.createBufferSource();
      src.buffer = st.buffer;
      var gain = ctx.createGain();
      var ramp = Math.min(xf, p.dur / 2);
      var at = st.t0 + p.rel;
      gain.gain.setValueAtTime(0, at);
      gain.gain.linearRampToValueAtTime(1, at + ramp);
      gain.gain.setValueAtTime(1, at + p.dur - ramp);
      gain.gain.linearRampToValueAtTime(0, at + p.dur);
      src.connect(gain);
      gain.connect(ctx.destination);
      src.start(at, p.offset, p.dur);
      st.nodes.push({ src: src, gain: gain });
    });
    st.playing = true;
    active = st;
    tick(st);
  }

  // reducePeaks makes the samples for the waveform: the largest sample of each bucket,
  // for each channel, clamped to -1..1. It is a copy. Wavesurfer scales the peaks it
  // gets when one is above 1, and it must never do that to the samples that play.
  function reducePeaks(buf) {
    var out = [];
    for (var c = 0; c < buf.numberOfChannels; c++) {
      var data = buf.getChannelData(c);
      var n = Math.min(PEAK_BUCKETS, data.length);
      var peaks = new Float32Array(n);
      var size = data.length / n;
      for (var i = 0; i < n; i++) {
        var end = Math.min(data.length, Math.ceil((i + 1) * size));
        var best = 0;
        for (var j = Math.floor(i * size); j < end; j++) {
          if (Math.abs(data[j]) > Math.abs(best)) best = data[j];
        }
        peaks[i] = Math.max(-1, Math.min(1, best));
      }
      out.push(peaks);
    }
    return out;
  }

  function ensureContext() {
    // On iOS 17 and later, "playback" makes the sound ignore the silent switch.
    try {
      if (navigator.audioSession) navigator.audioSession.type = "playback";
    } catch (e) { /* a browser without the setting plays as before */ }
    if (!ctx) ctx = new (window.AudioContext || window.webkitAudioContext)();
    return ctx;
  }

  // load starts the one read of the audio for a panel. It does nothing when a load
  // runs or has finished, so a second click on 审阅 makes no second request. After
  // an error, st.loading is null, and the 重试 button calls load again.
  function load(st) {
    if (st.loading) return st.loading;
    ensureContext();
    st.retryable = false;
    status(st, "正在加载音频", false);
    st.loading = loadSource(st.root.dataset.preview, function (got, total) {
      status(st, total > 0
        ? "正在加载音频 " + Math.min(100, Math.floor(100 * got / total)) + "%"
        : "正在加载音频 " + megabytes(got), false);
    }, function () {
      status(st, "正在解码", false);
    }).then(function (buf) {
      st.buffer = buf;
      status(st, "", false);
      var peaks = reducePeaks(buf);
      st.root.dispatchEvent(new CustomEvent("preview:decoded", {
        bubbles: true, detail: { peaks: peaks, duration: buf.duration }
      }));
    }, function (err) {
      st.loading = null;
      st.retryable = true;
      status(st, (err && err.message === "无法加载音频") ? err.message : "无法加载或解码音频", true);
      throw err;
    });
    // The caller of load shows nothing more. The status line has the message.
    st.loading.catch(function () {});
    return st.loading;
  }

  // ready makes sure the context runs and the buffer is decoded. A click handler
  // calls it, so the browser allows the audio.
  function ready(st) {
    var resumed = ensureContext().resume();
    if (!st.map) {
      status(st, "还没有找到停顿。请先选择“查找停顿”。", true);
      return Promise.reject(new Error("no edl"));
    }
    return Promise.all([resumed, load(st)]);
  }

  function play(root, from, to, audition) {
    var st = state(root);
    ready(st).then(function () {
      // The EDL can change while the audio loads. Clamp to the current map.
      var max = duration(st);
      var a = from === null ? st.pos : from;
      if (from === null && a >= max - 0.001) a = 0;
      a = Math.min(Math.max(0, a), max);
      var b = to === null ? max : Math.min(Math.max(a, to), max);
      if (b - a <= 0.001) return;
      st.auditioning = audition;
      start(st, a, b);
    }).catch(function () { /* ready() showed the message */ });
  }

  function convert(map, v, fromMode, toMode) {
    if (fromMode === toMode) return v;
    return toMode === "source" ? toSource(map, v) : toOutput(map, v);
  }

  // setMode keeps the play position. It maps the position, and the end of a window.
  function setMode(st, mode) {
    if (mode === st.mode) return;
    st.scrub = null; // a scrub value is in the time of the old mode
    var pos = position(st);
    var end = st.end;
    var was = st.playing;
    var audition = st.auditioning;
    var oldMode = st.mode;
    if (was) stopNodes(st);
    st.mode = mode;
    if (st.map) {
      pos = convert(st.map, pos, oldMode, mode);
      end = convert(st.map, end, oldMode, mode);
    }
    st.pos = pos;
    if (was) {
      st.playing = false;
      start(st, pos, audition ? Math.max(pos, end) : duration(st));
      st.auditioning = audition;
    }
    draw(st);
  }

  // onEDL replaces the intervals. A playing preview starts again from the mapped position.
  function onEDL(root, edl) {
    var st = state(root);
    var old = st.map;
    var pos = position(st);
    var end = st.end;
    var was = st.playing;
    var audition = st.auditioning;
    if (was) stopNodes(st);
    st.edl = edl;
    st.map = edl ? buildMap(edl.source_duration, removed(edl)) : null;
    if (!st.map) {
      st.playing = false;
      st.auditioning = false;
      st.pos = 0;
      if (active === st) active = null;
      draw(st);
      return;
    }
    if (old && st.mode === "cleaned") {
      // The position is output time, which the new cuts change. Go through source time.
      pos = toOutput(st.map, toSource(old, pos));
      end = toOutput(st.map, toSource(old, end));
    }
    st.pos = Math.min(pos, duration(st));
    if (was) {
      st.playing = false;
      start(st, st.pos, audition ? Math.min(Math.max(st.pos, end), duration(st)) : duration(st));
      st.auditioning = audition;
    }
    draw(st);
  }

  // playRange plays a source range with pad seconds before and after it, in the
  // current mode.
  function playRange(root, start, end, pad) {
    var st = state(root);
    if (!st.map) return;
    var a;
    var b;
    if (st.mode === "source") {
      a = start - pad;
      b = end + pad;
    } else {
      // A cut is one point in output time. A range that stays has its own length.
      a = toOutput(st.map, start) - pad;
      b = toOutput(st.map, end) + pad;
    }
    play(root, Math.max(0, a), b, true);
  }

  // around plays 2 s before and 2 s after one segment, in the current mode.
  function around(root, index) {
    var st = state(root);
    var seg = st.edl && st.edl.segments[index];
    if (!seg) return;
    playRange(root, seg.start, seg.end, AROUND_SECONDS);
  }

  // transcript.js sends this event for 试听所选: 1 s before and 1 s after the range.
  document.addEventListener("transcript:audition", function (ev) {
    var root = ev.target.closest && ev.target.closest(".review");
    var d = ev.detail;
    if (root && d && typeof d.start === "number" && typeof d.end === "number") {
      playRange(root, d.start, d.end, AUDITION_SECONDS);
    }
  });

  document.addEventListener("review:edl", function (ev) {
    var root = ev.target;
    if (root && root.classList && root.classList.contains("review")) onEDL(root, ev.detail);
  });

  // moveTo sets the position, in the time of the current mode. A playing preview
  // starts again there and plays to the end.
  function moveTo(st, pos) {
    pos = Math.min(Math.max(0, pos), duration(st));
    var was = st.playing;
    st.pos = pos;
    if (was) {
      st.playing = false;
      st.auditioning = false;
      start(st, pos, duration(st));
    }
    draw(st);
  }

  // seek moves the position to a source time.
  function seek(root, src) {
    var st = state(root);
    if (!st.map) return;
    moveTo(st, st.mode === "source" ? src : toOutput(st.map, src));
  }

  // transcript.js sends this event when the user clicks a unit of the transcript.
  // review.js sends review:seek when the user clicks the waveform.
  function onSeekEvent(ev) {
    var root = ev.target.closest && ev.target.closest(".review");
    if (root && ev.detail && typeof ev.detail.time === "number") seek(root, ev.detail.time);
  }
  document.addEventListener("transcript:seek", onSeekEvent);
  document.addEventListener("review:seek", onSeekEvent);

  // The seek bar: "input" shows the value while the user drags it or presses a key.
  // "change" moves the position, so a drag does not restart the audio at each step.
  var scrubbing = null; // the panel whose seek bar the user holds now
  document.addEventListener("input", function (ev) {
    var bar = ev.target.closest && ev.target.closest(".preview-seek");
    var root = bar && bar.closest(".review");
    if (!root) return;
    var st = state(root);
    st.scrub = Number(bar.value);
    scrubbing = st;
    draw(st);
  });
  document.addEventListener("change", function (ev) {
    var bar = ev.target.closest && ev.target.closest(".preview-seek");
    var root = bar && bar.closest(".review");
    if (!root) return;
    var st = state(root);
    st.scrub = null;
    scrubbing = null;
    moveTo(st, Number(bar.value));
  });
  // A browser sends no "change" when the user drags the bar and lets go at the value
  // where it started. Without a reset, the display would stay on the scrub value. When
  // the pointer ends, or the bar loses focus, a scrub that is still open is dropped.
  // The reset waits one task, so a "change" for the same release runs first.
  function endScrub() {
    var st = scrubbing;
    if (!st) return;
    setTimeout(function () {
      if (scrubbing !== st) return;
      scrubbing = null;
      st.scrub = null;
      draw(st);
    }, 0);
  }
  document.addEventListener("pointerup", endScrub, true);
  document.addEventListener("pointercancel", endScrub, true);
  document.addEventListener("focusout", endScrub, true);

  // review.js asks for the load when it opens a panel.
  document.addEventListener("review:open", function (ev) {
    var root = ev.target;
    if (root && root.classList && root.classList.contains("review")) load(state(root));
  });

  document.addEventListener("click", function (ev) {
    var t = ev.target;
    if (!t.closest) return;
    var root = t.closest(".review");
    if (!root) return;
    var st = state(root);
    if (t.closest(".preview-play")) {
      if (st.playing) stop(st);
      else play(root, null, null, false);
    } else if (t.closest(".preview-mode")) {
      setMode(st, t.closest(".preview-mode").dataset.mode);
    } else if (t.closest(".preview-retry")) {
      load(st);
    } else if (t.closest(".review-around")) {
      var row = t.closest(".review-list li");
      if (row) around(root, Number(row.dataset.index));
    }
  });
})();

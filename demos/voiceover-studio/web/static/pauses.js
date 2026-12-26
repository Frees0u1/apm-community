// Pauses: starts pause detection for one recording and shows its progress (SSE).
// The page can replace the recording list after an upload, so one click handler
// on the document serves every Find pauses button.
(function () {
  "use strict";

  function fmt(seconds) {
    var s = Math.max(0, seconds);
    var m = Math.floor(s / 60);
    return m + ":" + (s - m * 60).toFixed(1).padStart(4, "0");
  }

  function el(tag, text, cls) {
    var e = document.createElement(tag);
    if (text !== undefined) e.textContent = text;
    if (cls) e.className = cls;
    return e;
  }

  // The reply is shown with textContent only: no HTML from the server is parsed.
  function showResult(box, sum) {
    box.replaceChildren();
    var removed = sum.removed_seconds.toFixed(1);
    box.appendChild(el("p",
      sum.segments + " segments, " + removed + " s removed. Duration " +
      fmt(sum.source_seconds) + " before, " + fmt(sum.output_seconds) + " after. " +
      sum.suggestions + " filler suggestions (not applied)."));
    if (sum.by_reason) {
      var parts = Object.keys(sum.by_reason).sort().map(function (r) {
        return r + ": " + sum.by_reason[r];
      });
      if (parts.length) box.appendChild(el("p", "By reason: " + parts.join(", ") + "."));
    }
    if (sum.missing_lines && sum.missing_lines.length) {
      box.appendChild(el("p", sum.missing_lines.length + " script lines not read:"));
      var missing = el("ul", undefined, "pauses-list");
      sum.missing_lines.forEach(function (m) {
        missing.appendChild(el("li", "Line " + (m.index + 1) + ": " + m.text));
      });
      box.appendChild(missing);
    }
    if (sum.asr_error) box.appendChild(el("p", sum.asr_error, "pauses-asr-error"));
    if (sum.asr_skipped) box.appendChild(el("p", sum.asr_skipped, "pauses-asr-error"));
    if (sum.items && sum.items.length) {
      var list = el("ul", undefined, "pauses-list");
      sum.items.forEach(function (s) {
        var what = s.action === "shorten" ? "shorten to " + s.keep.toFixed(2) + " s" : "cut";
        var text = fmt(s.start) + " - " + fmt(s.end) + ": " + what + " (" + s.reason + ")";
        if (s.suggestion) text += ", suggestion";
        list.appendChild(el("li", text));
      });
      box.appendChild(list);
    }
    box.hidden = false;
  }

  function follow(root) {
    var button = root.querySelector(".pauses-btn");
    var bar = root.querySelector(".pauses-bar");
    var status = root.querySelector(".pauses-status");
    var result = root.querySelector(".pauses-result");
    var finished = false;
    var es = new EventSource(root.dataset.events);

    function end(msg, isError) {
      finished = true;
      es.close();
      bar.hidden = true;
      button.disabled = false;
      status.textContent = msg;
      status.dataset.state = isError ? "error" : "idle";
    }

    es.addEventListener("progress", function (ev) {
      var p = JSON.parse(ev.data).progress;
      bar.hidden = false;
      bar.value = p;
      status.textContent = "Finding pauses: " + Math.round(p * 100) + "%";
    });
    es.addEventListener("done", function (ev) {
      showResult(result, JSON.parse(ev.data));
      end("Done", false);
      // The review panel of this recording listens for this event and loads the new EDL.
      root.dispatchEvent(new CustomEvent("pauses:done", { bubbles: true }));
    });
    es.addEventListener("error", function (ev) {
      // A named error event carries data. A dropped connection has none.
      if (ev.data) {
        end(JSON.parse(ev.data).error || "Detection failed", true);
      } else if (!finished) {
        end("The connection to the server was lost", true);
      }
    });
  }

  document.addEventListener("click", function (ev) {
    var button = ev.target.closest && ev.target.closest(".pauses-btn");
    if (!button) return;
    var root = button.closest(".pauses");
    var status = root.querySelector(".pauses-status");
    var result = root.querySelector(".pauses-result");
    button.disabled = true;
    result.hidden = true;
    status.dataset.state = "idle";
    status.textContent = "Starting";
    fetch(root.dataset.start, { method: "POST" }).then(function (r) {
      if (!r.ok) {
        return r.text().then(function (t) { throw new Error(t.trim() || "Request failed"); });
      }
      follow(root);
    }).catch(function (err) {
      button.disabled = false;
      status.dataset.state = "error";
      status.textContent = err.message;
    });
  });
})();

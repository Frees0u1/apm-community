// Render: htmx does not swap an error reply by default. The render route
// answers an error with a small HTML fragment, so swap it into the target.
(function () {
  "use strict";
  document.body.addEventListener("htmx:beforeSwap", function (ev) {
    var xhr = ev.detail.xhr;
    var path = (xhr && xhr.responseURL) || "";
    if (xhr.status >= 400 && /\/recordings\/[0-9a-f]+\/render$/.test(path)) {
      ev.detail.shouldSwap = true;
      ev.detail.isError = false;
    }
  });

  // Blocked-reason hint. It shows while a recording has no detection result
  // (edl.json answers 404) and hides once a detection ran or an EDL loaded.
  function hintOf(node) {
    var li = node && node.closest && node.closest("li");
    return li && li.querySelector(".render-hint");
  }

  document.addEventListener("pauses:done", function (ev) {
    var hint = hintOf(ev.target);
    if (hint) hint.hidden = true;
  });

  document.addEventListener("review:edl", function (ev) {
    var hint = hintOf(ev.target);
    if (hint) hint.hidden = ev.detail !== null;
  });

  // The review panel fetches edl.json only when it opens. Ask once at page load.
  function checkAtLoad() {
    document.querySelectorAll(".review[data-edl]").forEach(function (root) {
      var hint = hintOf(root);
      if (!hint || root.dataset.hintChecked) return;
      root.dataset.hintChecked = "1";
      fetch(root.dataset.edl, { headers: { Accept: "application/json" } }).then(function (r) {
        hint.hidden = r.ok;
      }).catch(function () {
        hint.hidden = false;
      });
    });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", checkAtLoad);
  else checkAtLoad();

  // recorder.js replaces the recordings list after an upload. Check the new items too.
  var list = document.getElementById("recordings");
  if (list && list.parentNode && window.MutationObserver) {
    new MutationObserver(checkAtLoad).observe(list.parentNode, { childList: true });
  }
})();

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
})();

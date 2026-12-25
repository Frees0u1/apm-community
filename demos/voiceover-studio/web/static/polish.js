// Script polish: the Reject button clears the panel in the browser and sends no
// request. Error replies (4xx, 5xx) hold a message, so htmx must swap them in.
(function () {
  document.addEventListener("click", function (e) {
    var t = e.target;
    if (!(t instanceof Element) || !t.closest("[data-polish-reject]")) return;
    var panel = document.getElementById("polish-panel");
    if (panel) panel.innerHTML = "";
  });
  document.body.addEventListener("htmx:beforeSwap", function (e) {
    var target = e.detail.target;
    if (target && target.id === "polish-panel" && e.detail.xhr.status >= 400) {
      e.detail.shouldSwap = true;
      e.detail.isError = false;
    }
  });
})();

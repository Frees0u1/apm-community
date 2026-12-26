// Glossary: the remove button of each pair posts {old, new} and removes the row.
(function () {
  "use strict";
  var root = document.querySelector(".glossary");
  if (!root) return;
  var list = root.querySelector(".glossary-list");
  var empty = root.querySelector(".glossary-empty");
  var status = root.querySelector(".glossary-status");

  function fail(text) {
    status.textContent = text;
    status.hidden = false;
  }

  function sync() {
    empty.hidden = list.children.length > 0;
  }

  list.addEventListener("click", function (ev) {
    var btn = ev.target.closest && ev.target.closest(".glossary-remove");
    if (!btn) return;
    var row = btn.closest(".glossary-item");
    if (!row || btn.disabled) return;
    btn.disabled = true;
    status.hidden = true;
    fetch(root.dataset.remove, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify({ old: row.dataset.old, new: row.dataset.new }),
    }).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      row.classList.add("glossary-leaving");
      var done = function () {
        row.remove();
        sync();
      };
      var reduce = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (reduce) done();
      else {
        row.addEventListener("transitionend", done, { once: true });
        setTimeout(function () {
          if (row.isConnected) done();
        }, 400);
      }
    }).catch(function () {
      btn.disabled = false;
      fail("删除失败,请重试。");
    });
  });
})();

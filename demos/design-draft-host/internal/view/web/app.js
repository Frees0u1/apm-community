"use strict";

const galleryEl = document.getElementById("gallery");
const filterEl = document.getElementById("status-filter");
const noteEl = document.getElementById("note");

// Every text from a draft goes in with textContent, never as HTML.
function el(tag, props, ...kids) {
  const node = document.createElement(tag);
  Object.assign(node, props || {});
  for (const k of kids) node.append(k);
  return node;
}

function link(href, text) {
  return el("a", { href, textContent: text });
}

function size(bytes) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KiB";
  return (bytes / 1024 / 1024).toFixed(1) + " MiB";
}

function day(iso) {
  return String(iso).slice(0, 16).replace("T", " ");
}

// Group by PR first, then by issue, then the rest.
function groupOf(d) {
  if (d.pr > 0) return { key: "pr:" + d.pr, order: 0, num: d.pr, label: "PR #" + d.pr };
  if (d.issue > 0) return { key: "issue:" + d.issue, order: 1, num: d.issue, label: "Issue #" + d.issue };
  return { key: "none", order: 2, num: 0, label: "No PR or issue" };
}

function history(d) {
  const table = el("table", { className: "revs" });
  table.append(el("caption", { className: "sr", textContent: "Revisions of " + d.slug }));
  const head = el("tr");
  for (const h of ["Rev", "Date", "Note", "Commit", "Entry", "Files", "Size", ""]) {
    head.append(el("th", { scope: "col", textContent: h }));
  }
  table.append(head);
  const revs = d.revisions.slice().reverse();
  for (const r of revs) {
    const slug = encodeURIComponent(d.slug);
    const tr = el("tr");
    tr.append(
      el("td", { className: "num", textContent: "r" + r.n }),
      el("td", { className: "num", textContent: day(r.createdAt) }),
      el("td", { textContent: r.note || "" }),
      el("td", { className: "mono", textContent: (r.commit || "").slice(0, 10) }),
      el("td", { className: "mono", textContent: r.entry }),
      el("td", { className: "num", textContent: String(r.files) }),
      el("td", { className: "num", textContent: size(r.bytes) }),
    );
    const acts = el("td", { className: "acts" });
    acts.append(link("/p/" + slug + "/r" + r.n + "/", "Preview"));
    if (d.revisions.length > 1 && r.n !== d.revisions[0].n) {
      const i = d.revisions.findIndex((x) => x.n === r.n);
      const prev = d.revisions[i - 1].n;
      acts.append(link("/compare/" + slug + "/?a=" + prev + "&b=" + r.n, "Compare with r" + prev));
    }
    tr.append(acts);
    table.append(tr);
  }
  return table;
}

function card(d) {
  const slug = encodeURIComponent(d.slug);
  const head = el("div", { className: "head" });
  head.append(
    el("span", { className: "slug", textContent: d.slug }),
    el("span", { className: "title", textContent: d.title }),
    el("span", { className: "badge " + d.status, textContent: d.status }),
  );
  const box = el("article", { className: "draft" }, head);
  if (d.revisions.length) {
    const top = el("p", { className: "open" });
    top.append(link("/p/" + slug + "/r" + d.revisions[d.revisions.length - 1].n + "/", "Preview newest"),
      link("/d/" + slug + "/", "Open newest"));
    box.append(top, history(d));
  } else {
    box.append(el("p", { className: "note", textContent: "No revision yet." }));
  }
  return box;
}

function render(drafts) {
  const want = filterEl.value;
  const shown = drafts.filter((d) => want === "all" || d.status === want);
  galleryEl.replaceChildren();
  noteEl.textContent = shown.length ? "" : "No drafts for this filter.";
  const groups = new Map();
  for (const d of shown) {
    const g = groupOf(d);
    if (!groups.has(g.key)) groups.set(g.key, { g, items: [] });
    groups.get(g.key).items.push(d);
  }
  const ordered = [...groups.values()].sort((a, b) => a.g.order - b.g.order || b.g.num - a.g.num);
  for (const { g, items } of ordered) {
    const sec = el("section", { className: "group" }, el("h2", { textContent: g.label }));
    for (const d of items) sec.append(card(d));
    galleryEl.append(sec);
  }
}

let drafts = [];
filterEl.addEventListener("change", () => render(drafts));
fetch("/api/drafts")
  .then((res) => {
    if (!res.ok) throw new Error("HTTP " + res.status);
    return res.json();
  })
  .then((data) => { drafts = data; render(drafts); })
  .catch((err) => { noteEl.textContent = "Could not load the drafts: " + err.message; });

"use strict";

const token = document.querySelector('meta[name="ddh-token"]').content;
const statusEl = document.getElementById("status");
const listEl = document.getElementById("drafts");
const emptyEl = document.getElementById("empty");

function say(text, kind) {
  statusEl.textContent = text || "";
  statusEl.className = "status" + (kind ? " " + kind : "");
}

async function api(method, url, body) {
  const opts = { method, headers: { "X-DDH-Token": token } };
  if (body instanceof FormData) {
    opts.body = body;
  } else if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(url, opts);
  if (res.status === 204) return null;
  let data = null;
  try { data = await res.json(); } catch (e) { /* no body */ }
  if (!res.ok) throw new Error((data && data.error) || "HTTP " + res.status);
  return data;
}

function el(tag, props, ...kids) {
  const node = document.createElement(tag);
  Object.assign(node, props || {});
  for (const k of kids) node.append(k);
  return node;
}

async function run(label, fn) {
  say(label + "...");
  try {
    await fn();
    say(label + ": done", "ok");
  } catch (err) {
    say(label + ": " + err.message, "error");
  }
  await refresh();
}

// Read a dropped folder into [{file, path}] with relative paths.
async function readEntry(entry, prefix, out) {
  if (entry.isFile) {
    const file = await new Promise((ok, no) => entry.file(ok, no));
    out.push({ file, path: prefix + entry.name });
  } else if (entry.isDirectory) {
    const reader = entry.createReader();
    for (;;) {
      const batch = await new Promise((ok, no) => reader.readEntries(ok, no));
      if (!batch.length) break;
      for (const e of batch) await readEntry(e, prefix + entry.name + "/", out);
    }
  }
}

async function collectDrop(dt) {
  const out = [];
  const entries = [];
  for (const item of dt.items || []) {
    const e = item.webkitGetAsEntry && item.webkitGetAsEntry();
    if (e) entries.push(e);
  }
  if (!entries.length) return [...dt.files].map((file) => ({ file, path: file.name }));
  for (const e of entries) await readEntry(e, "", out);
  return out;
}

function upload(slug, items, note, commit) {
  return run("Upload to " + slug, async () => {
    if (!items.length) throw new Error("no files");
    const form = new FormData();
    form.append("note", note);
    form.append("commit", commit);
    // A folder drop has one top folder: the server removes it.
    for (const it of items) form.append("files", it.file, it.path);
    await api("POST", "/api/drafts/" + encodeURIComponent(slug) + "/revisions", form);
  });
}

function draftCard(d) {
  const note = el("input", { placeholder: "note", ariaLabel: "Revision note" });
  const commit = el("input", { placeholder: "commit", ariaLabel: "Commit" });
  const files = el("input", { type: "file", multiple: true, hidden: true });
  const dir = el("input", { type: "file", hidden: true });
  dir.webkitdirectory = true;
  const pickFiles = el("button", { type: "button", textContent: "Choose files" });
  const pickDir = el("button", { type: "button", textContent: "Choose folder" });
  pickFiles.onclick = () => files.click();
  pickDir.onclick = () => dir.click();
  const chosen = (input) => () => {
    const items = [...input.files].map((file) => ({ file, path: file.webkitRelativePath || file.name }));
    upload(d.slug, items, note.value, commit.value);
  };
  files.onchange = chosen(files);
  dir.onchange = chosen(dir);

  const drop = el("div", { className: "drop", tabIndex: 0 },
    el("div", { textContent: "Drop a zip, a tar.gz, a file or a folder here" }),
    el("div", { className: "fields" }, note, commit),
    el("div", { className: "pick" }, pickFiles, pickDir, files, dir));
  drop.ondragover = (e) => { e.preventDefault(); drop.classList.add("over"); };
  drop.ondragleave = () => drop.classList.remove("over");
  drop.ondrop = async (e) => {
    e.preventDefault();
    drop.classList.remove("over");
    const items = await collectDrop(e.dataTransfer);
    upload(d.slug, items, note.value, commit.value);
  };

  const rows = d.revisions.map((r) => {
    const del = el("button", { type: "button", className: "danger", textContent: "Delete" });
    del.onclick = () => confirm("Delete r" + r.n + " of " + d.slug + "?") &&
      run("Delete r" + r.n, () => api("DELETE", "/api/drafts/" + encodeURIComponent(d.slug) + "/revisions/" + r.n));
    return el("tr", {},
      el("td", { className: "num", textContent: "r" + r.n }),
      el("td", { textContent: new Date(r.createdAt).toLocaleString() }),
      el("td", { textContent: r.entry }),
      el("td", { className: "num", textContent: r.files + " files" }),
      el("td", { textContent: r.note }),
      el("td", { textContent: r.commit }),
      el("td", {}, del));
  });
  const table = el("table", { className: "revs" },
    el("thead", {}, el("tr", {}, ...["Rev", "Created", "Entry", "Size", "Note", "Commit", ""].map((t) => el("th", { textContent: t })))),
    el("tbody", {}, ...rows));

  const title = el("input", { value: d.title, ariaLabel: "Title" });
  const pr = el("input", { type: "number", min: 0, value: d.pr, ariaLabel: "PR number" });
  const issue = el("input", { type: "number", min: 0, value: d.issue, ariaLabel: "Issue number" });
  const statusSel = el("select", { ariaLabel: "Status" },
    el("option", { value: "active", textContent: "active" }),
    el("option", { value: "archived", textContent: "archived" }));
  statusSel.value = d.status;
  const save = el("button", { type: "button", className: "primary", textContent: "Save" });
  save.onclick = () => run("Save " + d.slug, () => api("PATCH", "/api/drafts/" + encodeURIComponent(d.slug), {
    title: title.value, pr: Number(pr.value) || 0, issue: Number(issue.value) || 0, status: statusSel.value,
  }));
  const edit = el("div", { className: "edit" }, title, pr, issue, statusSel, save);

  const editBtn = el("button", { type: "button", textContent: "Edit" });
  editBtn.onclick = () => edit.classList.toggle("open");
  const delBtn = el("button", { type: "button", className: "danger", textContent: "Delete draft" });
  delBtn.onclick = () => confirm("Delete draft " + d.slug + " and all its revisions?") &&
    run("Delete " + d.slug, () => api("DELETE", "/api/drafts/" + encodeURIComponent(d.slug)));

  const links = [d.pr ? "PR #" + d.pr : "", d.issue ? "issue #" + d.issue : ""].filter(Boolean).join(" · ");
  return el("section", { className: "draft" },
    el("div", { className: "head" },
      el("span", { className: "slug", textContent: d.slug }),
      el("span", { className: "badge" + (d.status === "archived" ? " archived" : ""), textContent: d.status }),
      el("span", { className: "title", textContent: [d.title, links].filter(Boolean).join(" · ") }),
      el("span", { className: "actions" }, editBtn, delBtn)),
    edit,
    d.revisions.length ? table : el("p", { className: "empty", textContent: "No revisions." }),
    drop);
}

async function refresh() {
  const drafts = await api("GET", "/api/drafts");
  listEl.replaceChildren(...drafts.map(draftCard));
  emptyEl.hidden = drafts.length > 0;
}

document.getElementById("create").onsubmit = (e) => {
  e.preventDefault();
  const f = e.target;
  run("Create " + f.slug.value, async () => {
    await api("POST", "/api/drafts", {
      slug: f.slug.value, title: f.title.value, pr: Number(f.pr.value) || 0, issue: Number(f.issue.value) || 0,
    });
    f.reset();
  });
};

refresh().catch((err) => say(err.message, "error"));

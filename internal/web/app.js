"use strict";

const ui = Object.fromEntries(Array.from(document.querySelectorAll("[id]"), element => [element.id, element]));
let review;
let selected = null;
let visible = [];
let marks = new Set();
let storageKey;
let storageAvailable = true;
let downloadURL;
const symbols = { added: "+", changed: "~", deleted: "−" };
const kindOrder = { import: 0, variable: 1, constant: 1, struct: 2, interface: 2, type: 2, function: 3, method: 3 };

function applyTheme(theme) {
  document.documentElement.dataset.theme = theme;
  ui.theme.value = theme;
}

try {
  const saved = localStorage.getItem("semantic-review-theme");
  applyTheme(["light", "dark"].includes(saved) ? saved : "system");
} catch {
  ui.theme.title = "Browser storage is unavailable; theme changes will not survive reloads.";
}

ui.theme.addEventListener("change", () => {
  applyTheme(ui.theme.value);
  try {
    localStorage.setItem("semantic-review-theme", ui.theme.value);
  } catch {
    ui.theme.title = "Browser storage is unavailable; theme changes will not survive reloads.";
  }
});

function element(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function entryKey(entry) {
  return JSON.stringify([entry.kind, entry.name, entry.before, entry.after]);
}

function isReviewed(index) {
  return marks.has(entryKey(review.entries[index]));
}

function storageNotice() {
  ui["summary"].textContent = "Browser storage unavailable · marks reset when this page reloads";
}

function saveMarks() {
  if (!storageAvailable) return;
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(Array.from(marks)));
  } catch {
    storageAvailable = false;
    storageNotice();
  }
}

function updateProgress() {
  const count = review.entries.reduce((total, _, index) => total + Number(isReviewed(index)), 0);
  ui["progress-text"].textContent = `${count} of ${review.entries.length} reviewed`;
  ui.progress.max = Math.max(1, review.entries.length);
  ui.progress.value = count;
  ui.reset.disabled = count === 0;
}

function renderIndex() {
  const collapsed = new Set(Array.from(ui.entries.querySelectorAll("details:not([open])"), node => node.dataset.key));
  const query = ui.search.value.trim().toLowerCase();
  const filter = ui.filter.value;
  const groups = new Map();
  visible = [];
  review.entries.forEach((entry, index) => {
    const path = (entry.after || entry.before)?.path || entry.name;
    const searchable = [entry.name, entry.kind, path, entry.package?.name, entry.package?.directory].join(" ").toLowerCase();
    if (!searchable.includes(query)) return;
    if (filter === "pending" && isReviewed(index)) return;
    if (filter === "reviewed" && !isReviewed(index)) return;
    if (filter === "file" && entry.kind !== "file") return;
    const key = JSON.stringify(entry.package || null);
    if (!groups.has(key)) groups.set(key, { package: entry.package, entries: [], key });
    groups.get(key).entries.push({ entry, index, path });
  });
  const ordered = Array.from(groups.values()).sort((a, b) => {
    if (!a.package) return b.package ? 1 : 0;
    if (!b.package) return -1;
    return a.package.name.localeCompare(b.package.name) || a.package.directory.localeCompare(b.package.directory);
  });
  const fragment = document.createDocumentFragment();
  ordered.forEach(group => {
    const details = element("details", "package");
    details.dataset.key = group.key;
    details.open = !collapsed.has(group.key) || Boolean(query);
    const summary = element("summary");
    summary.append(element("strong", "", group.package?.name || "Other files"), element("span", "count", group.entries.length));
    if (group.package) summary.append(element("span", "package-path", group.package.directory));
    details.append(summary);
    group.entries.sort((a, b) =>
      (kindOrder[a.entry.kind] ?? 4) - (kindOrder[b.entry.kind] ?? 4) ||
      a.entry.name.localeCompare(b.entry.name) || a.path.localeCompare(b.path));
    group.entries.forEach(({ entry, index, path }) => {
      visible.push(index);
      const button = element("button", "entry");
      button.dataset.index = index;
      button.setAttribute("aria-current", String(selected === index));
      const marker = element("span", `entry-marker ${entry.change}`, symbols[entry.change] || "~");
      marker.setAttribute("aria-hidden", "true");
      const copy = element("span", "entry-copy");
      copy.append(element("span", "entry-name", entry.name), element("span", "entry-meta", `${entry.kind === "file" ? "unmatched / file" : entry.kind} · ${entry.change}`));
      button.append(marker, copy);
      button.title = path;
      if (isReviewed(index)) {
        const check = element("span", "review-check", "✓");
        check.setAttribute("aria-label", "Reviewed");
        button.append(check);
      }
      button.addEventListener("click", () => {
        select(index);
        if (matchMedia("(max-width: 700px)").matches) ui.detail.scrollIntoView({ behavior: "instant", block: "start" });
      });
      details.append(button);
    });
    fragment.append(details);
  });
  if (!visible.length) fragment.append(element("p", "index-message", review.entries.length ? "No changes match these filters. Try another search or show all changes." : "No changes between these revisions."));
  ui.entries.replaceChildren(fragment);
  ui["entry-count"].textContent = query || filter !== "all" ? `${visible.length} / ${review.entries.length}` : review.entries.length;
  updateProgress();
  updateNavigation();
}

function renderPatch(patch) {
  const fragment = document.createDocumentFragment();
  let oldLine = 0;
  let newLine = 0;
  let inHunk = false;
  let added = 0;
  let deleted = 0;
  const lines = patch.split("\n");
  if (lines.at(-1) === "") lines.pop();
  lines.forEach(text => {
    let kind = "metadata";
    let before = "";
    let after = "";
    const hunk = text.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
    if (text.startsWith("diff --git ")) inHunk = false;
    if (hunk) {
      oldLine = Number(hunk[1]);
      newLine = Number(hunk[2]);
      inHunk = true;
      kind = "hunk";
    } else if (inHunk && text.startsWith("+")) {
      kind = "addition";
      after = newLine++;
      added++;
    } else if (inHunk && text.startsWith("-")) {
      kind = "deletion";
      before = oldLine++;
      deleted++;
    } else if (inHunk && text.startsWith(" ")) {
      kind = "context";
      before = oldLine++;
      after = newLine++;
    }
    const row = element("div", `diff-line ${kind}`);
    const left = element("span", "line-number", before);
    const right = element("span", "line-number", after);
    left.setAttribute("aria-hidden", "true");
    right.setAttribute("aria-hidden", "true");
    row.append(left, right, element("span", "line-code", text));
    fragment.append(row);
  });
  if (!lines.length) fragment.append(element("p", "patch-empty", "No patch content for this selection."));
  ui.patch.replaceChildren(fragment);
  ui["line-stats"].replaceChildren(element("span", "added", `+${added}`), element("span", "deleted", `−${deleted}`));
  ui["line-stats"].title = "Added and removed lines in the displayed patch";
  ui.patch.scrollLeft = 0;
}

function updateNavigation() {
  const position = visible.indexOf(selected);
  ui.previous.disabled = !visible.length || position === 0;
  ui.next.disabled = !visible.length || position === visible.length - 1;
  ui.position.textContent = selected === null ? "Complete Git patch" : position < 0 ? "Selection is outside current filters" : `${position + 1} of ${visible.length} visible changes`;
}

function updateMarkButton() {
  ui.reviewed.hidden = selected === null;
  if (selected === null) return;
  const checked = isReviewed(selected);
  ui.reviewed.textContent = checked ? "✓ Reviewed" : "Mark reviewed";
  ui.reviewed.setAttribute("aria-pressed", String(checked));
}

function select(index) {
  selected = index;
  ui.status.hidden = true;
  ui.selection.hidden = false;
  ui.locations.replaceChildren();
  ui.reason.hidden = true;
  ui.change.className = "change-badge";
  if (index === null) {
    ui.kind.textContent = "All changed files";
    ui.name.textContent = "Full diff";
    ui.change.textContent = "Git patch";
    ui.locations.textContent = `${review.base.slice(0, 12)} → ${review.head.slice(0, 12)}`;
    ui["patch-caption"].textContent = "Ordinary Git diff · includes every changed file";
    renderPatch(review.diff);
  } else {
    const entry = review.entries[index];
    ui.kind.textContent = entry.kind === "file" ? "Unmatched / file" : entry.kind;
    ui.name.textContent = entry.name;
    ui.change.textContent = entry.change;
    ui.change.classList.add(entry.change);
    [["Base", entry.before], ["Head", entry.after]].forEach(([label, location]) => {
      if (!location) return;
      const row = element("div");
      row.append(element("span", "location-side", label), document.createTextNode(`${location.path}${location.start_line ? `:${location.start_line}–${location.end_line}` : ""}`));
      ui.locations.append(row);
    });
    ui["patch-caption"].textContent = entry.kind === "file" ? "Unmatched changes / file metadata" : "Focused declaration patch · for inspection, not staging";
    if (entry.reason) {
      ui.reason.textContent = entry.reason;
      ui.reason.hidden = false;
    }
    renderPatch(entry.diff);
  }
  ui["full-diff"].setAttribute("aria-pressed", String(index === null));
  updateMarkButton();
  renderIndex();
  ui.detail.scrollTop = 0;
}

function move(offset) {
  const position = visible.indexOf(selected);
  const target = position < 0 ? (offset > 0 ? 0 : visible.length - 1) : position + offset;
  if (target < 0 || target >= visible.length) return;
  select(visible[target]);
  const button = ui.entries.querySelector(`[data-index="${selected}"]`);
  button.closest("details").open = true;
  button.focus({ preventScroll: true });
  button.scrollIntoView({ block: "nearest" });
}

function toggleReviewed() {
  if (selected === null || !review) return;
  const key = entryKey(review.entries[selected]);
  if (marks.has(key)) marks.delete(key);
  else marks.add(key);
  saveMarks();
  updateMarkButton();
  renderIndex();
}

ui.search.addEventListener("input", () => { if (review) renderIndex(); });
ui.filter.addEventListener("change", () => { if (review) renderIndex(); });
ui["full-diff"].addEventListener("click", () => select(null));
ui.reviewed.addEventListener("click", toggleReviewed);
ui.previous.addEventListener("click", () => move(-1));
ui.next.addEventListener("click", () => move(1));
ui.wrap.addEventListener("change", () => ui.patch.classList.toggle("wrap", ui.wrap.checked));
ui.reset.addEventListener("click", () => {
  if (!confirm("Clear all review marks for these revisions in this tab?")) return;
  marks.clear();
  saveMarks();
  updateMarkButton();
  renderIndex();
});
ui.download.addEventListener("click", () => {
  if (downloadURL) URL.revokeObjectURL(downloadURL);
  const patch = selected === null ? review.diff : review.entries[selected].diff;
  downloadURL = URL.createObjectURL(new Blob([patch], { type: "text/plain;charset=utf-8" }));
  const anchor = element("a");
  anchor.href = downloadURL;
  anchor.download = `semantic-review-${review.base.slice(0, 8)}-${review.head.slice(0, 8)}${selected === null ? "" : "-focused"}.patch`;
  anchor.click();
});
window.addEventListener("keydown", event => {
  if (!review || event.ctrlKey || event.metaKey || event.altKey) return;
  if (event.target.closest("input, select, textarea") || event.target.isContentEditable) return;
  if (event.key === "/") { event.preventDefault(); ui.search.focus(); }
  if (event.key === "r") { event.preventDefault(); toggleReviewed(); }
  if (event.key === "d") { event.preventDefault(); select(null); }
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    if (!ui.entries.contains(event.target)) return;
    event.preventDefault();
    move(event.key === "ArrowDown" ? 1 : -1);
  }
});

async function load() {
  try {
    const response = await fetch("/api/review");
    if (!response.ok) throw new Error(`Server returned ${response.status}.`);
    review = await response.json();
    if (review.schema_version !== 1 || !Array.isArray(review.entries) || typeof review.diff !== "string") throw new Error("Unsupported review document.");
    ui.repository.textContent = review.repository.split("/").filter(Boolean).at(-1) || review.repository;
    ui.repository.title = review.repository;
    for (const side of ["base", "head"]) {
      ui[side].textContent = review[side].slice(0, 12);
      ui[side].title = review[side];
    }
    storageKey = JSON.stringify(["semantic-review", review.repository, review.base, review.head]);
    try {
      const saved = JSON.parse(sessionStorage.getItem(storageKey) || "[]");
      if (!Array.isArray(saved) || !saved.every(key => typeof key === "string")) throw new Error("Invalid review marks.");
      marks = new Set(saved);
    } catch {
      storageAvailable = false;
      storageNotice();
    }
    ui["full-diff"].disabled = false;
    renderIndex();
    if (visible.length) select(visible[0]);
    else {
      ui.status.replaceChildren(element("h2", "", "No changes between revisions"), element("p", "", "These commits have identical content. The full Git diff is still available above."));
    }
    document.title = `${ui.repository.textContent} · Semantic review`;
  } catch (error) {
    review = undefined;
    ui.repository.textContent = "Review unavailable";
    ui.status.replaceChildren(element("h2", "", "Could not load this review"), element("p", "", `${error.message} Check that the local server is still running, then retry.`));
    const retry = element("button", "primary", "Retry");
    retry.addEventListener("click", load);
    ui.status.append(retry);
    ui.status.hidden = false;
    ui.selection.hidden = true;
    ui.entries.replaceChildren(element("p", "index-message", "Review unavailable."));
    ui["full-diff"].disabled = true;
  }
}

load();

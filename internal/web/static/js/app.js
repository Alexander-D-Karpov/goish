// Entry point: menus, dialogs, shortcuts and the parts that a page needs.
import { $, $$, api, copy, copyFrom, icon, later, make, open, refresh, report, shut, store, t, toast, fetchParts, morph } from "/js/core.js";
import { load, prepare, depend } from "/js/forms.js";
import { connect, current } from "/js/live.js";

const { page, user, keys } = document.body.dataset;

async function switchTheme() {
  const root = document.documentElement, dark = matchMedia("(prefers-color-scheme: dark)").matches;
  const now = root.dataset.theme || (dark ? "dark" : "light"), next = now === "dark" ? "light" : "dark";
  root.dataset.theme = next;
  if (user) await api("PATCH", "/me", { theme: next }).catch(report);
  else store.set("theme", next);
}

export async function modal(url) {
  try {
    const dialog = await load(url, "modal");
    $("dialog.modal[data-once][open]")?.remove();
    dialog.dataset.once = "";
    open(dialog);
    prepare(dialog);
    ($("[autofocus]", dialog) || $("input:not([type=hidden])", dialog))?.focus();
  } catch (error) { report(error); }
}

// Keep the board mounted while the address bar points at the shareable issue URL.
let pendingPanel = 0;
const supportsPanel = ["plan", "project-board", "project-issues", "assigned", "issues"].includes(page);
if (!supportsPanel && history.state?.goishPanel) history.replaceState(null, "", location.href);

export async function panel(ref, restore = false) {
  const attempt = ++pendingPanel;
  const origin = history.state?.goishPanel?.origin || location.href;
  const from = document.activeElement;
  try {
    const dialog = await load(`/i/${ref}`, "panel");
    if (attempt !== pendingPanel) return;
    $("dialog.panel")?.remove();
    const key = dialog.dataset.ref;
    if (!restore) history.pushState({ goishPanel: { origin, ref: key } }, "", `/i/${key}`);
    dialog.addEventListener("close", () => {
      if (!dialog.isConnected) return;
      dialog.remove();
      from?.focus?.({ preventScroll: true });
      if (history.state?.goishPanel?.ref === key) history.back();
    }, { once: true });
    open(dialog);
    prepare(dialog);
  } catch (error) {
    if (attempt !== pendingPanel) return;
    if (restore) location.reload();
    else report(error);
  }
}

if (supportsPanel) addEventListener("popstate", event => {
  ++pendingPanel;
  const next = event.state?.goishPanel;
  if (next) return void panel(next.ref, true);
  $("dialog.panel[open]")?.close();
});

// clicks maps data attributes to actions, one listener serves the whole page.
const clicks = {
  questions: button => {
    const section = button.closest("dialog").querySelector("#panel-codex");
    section.open = true;
    const input = section.querySelector('textarea[name="answers:slots"]');
    input?.focus({ preventScroll: true });
    (input?.closest("label") || section).scrollIntoView({ block: "center" });
  },
  themeSwitch: switchTheme,
  copy: b => copy(b.dataset.copyIssue ? `${location.origin}/i/${b.dataset.copyIssue}` : b.dataset.copy),
  shut: b => shut(b.closest("dialog")),
  open: b => {
    const dialog = document.getElementById(b.dataset.open), form = $("form", dialog);
    const [name, value] = (b.dataset.fill || "").split(":");
    if (name) [...form.elements].filter(n => n.name?.split(":")[0] === name).forEach(n => n.value = value);
    b.closest("details.menu-box")?.removeAttribute("open");
    open(dialog);
    depend(form);
  },
  edit: b => {
    const item = document.getElementById(b.dataset.edit), form = $("[data-editor]", item), said = $(".said", item);
    form.hidden = !form.hidden;
    said.hidden = !form.hidden;
    b.closest("details")?.removeAttribute("open");
    if (!form.hidden) form.elements.body.focus();
  },
  preview: async b => {
    const area = b.form.elements.body, old = $("[data-shown]", b.form);
    if (old) { old.remove(); area.hidden = false; return; }
    const res = await fetch("/parts/markdown", { method: "POST", headers: { "X-CSRF-Token": document.body.dataset.csrf }, body: new URLSearchParams({ text: area.value }) });
    const box = make("div", { class: "box prose compact", "data-shown": true });
    box.innerHTML = res.ok ? await res.text() : "";
    area.after(box);
    area.hidden = true;
  },
  brief: async b => {
    b.setAttribute("aria-busy", "true");
    try { await copyFrom(b.dataset.brief); toast(t("Copied. Paste it to Claude Code, Codex or another agent")); }
    catch (error) { report(error); }
    b.removeAttribute("aria-busy");
  },
  formKind: b => {
    const form = b.closest("form");
    $$("[data-form-kind]", form).forEach(n => n.setAttribute("aria-selected", String(n === b)));
    form.elements.type.value = b.dataset.formKind;
    for (const group of $$("[data-form]", form)) {
      group.hidden = group.dataset.form !== b.dataset.formKind;
      $$("textarea", group).forEach(n => n.disabled = group.hidden);
    }
  },
  append: async a => {
    const fresh = await fetchParts(a.href, "list");
    const more = $("#part-list tbody, #part-list ul.items"), rows = $("tbody, ul.items", fresh), link = $("[data-append]", fresh);
    more.append(...rows.children);
    link ? a.replaceWith(link) : a.remove();
  },
};

document.addEventListener("click", event => {
  const inside = event.target.closest?.("details.menu-box");
  $$("details.menu-box[open]").forEach(d => d !== inside && !d.contains(event.target) && d.removeAttribute("open"));
  if (event.target.matches?.("dialog")) return outside(event);
  const plain = !event.ctrlKey && !event.metaKey && !event.shiftKey && event.button === 0;
  const node = event.target.closest?.("button, a, [data-copy]");
  if (!node) return;
  for (const name of Object.keys(clicks)) {
    if (node.dataset[name] === undefined || (node.tagName === "A" && !plain)) continue;
    event.preventDefault();
    return void Promise.resolve(clicks[name](node)).catch(report);
  }
  if (node.tagName !== "A" || !plain) return;
  const row = node.closest("tr[data-ref]");
  if (supportsPanel && row && matchMedia("(min-width: 720px)").matches && node.pathname === "/i/" + row.dataset.ref) {
    event.preventDefault();
    return void panel(row.dataset.ref);
  }
  if (node.dataset.modal !== undefined) { event.preventDefault(); modal(node.href); }
  if (node.dataset.palette !== undefined) { event.preventDefault(); palette(); }
  if (node.dataset.read) navigator.sendBeacon?.("/do/post/notifications/read", new URLSearchParams({ _csrf: document.body.dataset.csrf, "id:n": node.dataset.read }));
});

function outside(event) {
  const box = event.target.firstElementChild.getBoundingClientRect();
  const hit = event.clientX >= box.left && event.clientX <= box.right && event.clientY >= box.top && event.clientY <= box.bottom;
  const dirty = $$("textarea, input[name=title]", event.target).some(n => n.value !== n.defaultValue);
  if (!hit && !dirty) shut(event.target);
}

let finder;
export function palette() {
  if (!finder) {
    const input = make("input", { "aria-label": t("Search"), placeholder: t("Text, key or link"), autocomplete: "off", spellcheck: "false" });
    finder = make("dialog", { class: "modal" }, make("section", { class: "pop" }, make("div", { class: "find-row" }, icon("search"), input, make("button", { class: "btn plain icon", type: "button", "data-shut": true, "aria-label": t("Close") }, icon("x"))), make("div", { class: "found", id: "part-found" })));
    const find = later(async () => {
      const q = input.value.trim();
      const fresh = await fetchParts(`/search?q=${encodeURIComponent(q)}`, "found").catch(() => null);
      if (!fresh || q !== input.value.trim()) return;
      morph($(".found", finder), fresh.firstElementChild);
      select(0);
    }, 130);
    input.addEventListener("input", find);
    const hits = () => $$(".found a, .found button.hit", finder);
    const select = n => hits().forEach((h, i) => { h.setAttribute("aria-selected", String(i === n)); if (i === n) h.scrollIntoView({ block: "nearest" }); });
    input.addEventListener("keydown", e => {
      const list = hits(), at = list.findIndex(h => h.getAttribute("aria-selected") === "true");
      if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); select((at + (e.key === "ArrowDown" ? 1 : -1) + list.length) % list.length); }
      if (e.key === "Enter" && list.length) { e.preventDefault(); list[Math.max(at, 0)].click(); }
    });
    finder.addEventListener("close", () => finder.returnTo?.focus?.());
    document.body.append(finder);
    find();
  }
  finder.returnTo = document.activeElement;
  open(finder);
  const input = $("input", finder);
  input.focus();
  input.select();
}

function quickIdea() {
  const input = make("input", { class: "input", name: "title", required: true, maxlength: "200", "aria-label": t("New idea"), placeholder: t("Write an idea and press Enter"), autocomplete: "off" });
  const form = make("form", { class: "body", style: "padding: 18px 20px" }, make("div", { class: "row", style: "flex-wrap: nowrap" }, input, make("button", { class: "btn primary" }, t("Save"))), make("span", { class: "muted" }, t("Only you can see these")));
  const dialog = make("dialog", { class: "modal", "data-once": true }, make("div", { class: "pop" }, form));
  form.addEventListener("submit", async e => {
    e.preventDefault();
    try {
      const idea = await api("POST", "/ideas", { title: input.value });
      shut(dialog);
      toast(t("Idea saved"), t("View"), () => location.href = `/ideas/${idea.id}`);
      if (page === "ideas") refresh("list");
    } catch (error) { report(error); }
  });
  open(dialog);
  input.focus();
}

document.addEventListener("keydown", event => {
  if ((event.ctrlKey || event.metaKey) && event.code === "KeyK") { event.preventDefault(); return palette(); }
  if ((event.ctrlKey || event.metaKey) && event.key === "Enter") return void event.target.form?.requestSubmit();
  if (event.key === "Escape") $$("details.menu-box[open]").forEach(d => { d.removeAttribute("open"); $("summary", d).focus(); });
  if (event.ctrlKey || event.metaKey || event.altKey || event.target.closest("input, textarea, select, [contenteditable]") || $("dialog[open]")) return;
  if (event.key === "/") { event.preventDefault(); return palette(); }
  if (!keys) return;
  const key = document.body.dataset.key || "";
  if (event.code === "KeyC") { event.preventDefault(); modal("/new" + (key ? `?project=${key}` : "")); }
  if (event.code === "KeyI") { event.preventDefault(); quickIdea(); }
});

addEventListener("popstate", () => page === "inbox" && location.reload());

prepare();
document.documentElement.classList.add("js");
const extra = { plan: "board", "project-board": "board", chat: "chat", codex: "codex", settings: "account", token: "account", secret: "account" }[page];
const modules = { board: () => import("/js/board.js"), chat: () => import("/js/chat.js"), codex: () => import("/js/codex.js"), account: () => import("/js/account.js") };
const beginLive = () => {
  if (user || ["catalog","project-public","project-board","project-issues","roadmap","release","releases","issue","epic","search"].includes(page) || $("#part-board, [data-issue], #part-list")) connect();
};
if (extra) modules[extra]().then(beginLive);
else beginLive();
if (location.hash.startsWith("#c-")) document.getElementById(location.hash.slice(1))?.classList.add("flash");
if (current() && !user) $$("form[data-do]").forEach(f => f.remove());
if (user && "serviceWorker" in navigator && document.body.dataset.push) navigator.serviceWorker.register("/sw.js").catch(() => {});

// Milestones share the navigation clock. Only subtract endpoints of the same
// phase: connections can be reused and the first paint can precede load or HTML end.
function showTiming() {
  const details = $(".timing"), perf = window.performance;
  const nav = perf?.getEntriesByType?.("navigation")[0];
  if (!details || !nav) return;
  const duration = (start, end) => start > 0 && end >= start ? end - start : undefined;
  const metric = name => nav.serverTiming?.find(m => m.name === name)?.duration;
  const server = metric("app"), wait = duration(nav.requestStart, nav.responseStart);
  const resources = perf.getEntriesByType("resource");
  // Exclude API calls, user content, errors and opaque cross-origin entries.
  const assets = resources.filter(r => r.name.startsWith(location.origin + "/assets/") &&
    r.decodedBodySize > 0 && Number.isFinite(r.transferSize) && !(r.responseStatus >= 400));
  if (assets.length) {
    const cached = $("[data-assets-cached]", details), size = $("[data-assets-size]", details);
    cached.textContent = `${assets.filter(r => r.transferSize === 0).length} / ${assets.length}`;
    size.textContent = `${Math.ceil(assets.reduce((n, r) => n + r.transferSize, 0) / 1024)} ${t("KB")}`;
    cached.parentElement.hidden = size.parentElement.hidden = false;
  }
  const href = $('link[rel="stylesheet"]')?.href;
  const style = resources.find(r => r.name === href && r.responseEnd > 0);
  const fonts = resources.filter(r => /\.woff2?(\?|$)/.test(r.name) && r.responseEnd > 0);
  const values = {
    first: nav.responseStart, html: nav.responseEnd,
    css: style?.responseEnd, fonts: fonts.length ? Math.max(...fonts.map(r => r.responseEnd)) : undefined,
    total: nav.loadEventEnd || nav.loadEventStart,
    before: nav.requestStart, dns: duration(nav.domainLookupStart, nav.domainLookupEnd),
    connect: duration(nav.connectStart, nav.connectEnd), wait, server, render: metric("render"),
    transit: wait >= server ? wait - server : undefined,
    download: duration(nav.responseStart, nav.responseEnd),
    style: duration(style?.startTime, style?.responseEnd)
  };
  function render(paint) {
    values.paint = paint;
    values.after = duration(nav.responseEnd, paint);
    for (const el of $$("[data-ms]", details)) {
      const name = el.dataset.ms, ms = values[name];
      if (!Number.isFinite(ms) || ms < 0 || (!ms && ["before", "connect", "dns", "first", "html", "paint", "total"].includes(name))) continue;
      el.textContent = t("%d ms", Math.round(ms));
      const row = el.closest(".timing-row");
      if (row) row.hidden = false;
    }
  }
  const fcp = "first-contentful-paint";
  const paint = perf.getEntriesByName(fcp)[0];
  render(paint?.startTime);
  details.hidden = false;
  document.addEventListener("click", e => { if (!details.contains(e.target)) details.open = false; });
  document.addEventListener("keydown", e => {
    if (e.key === "Escape" && details.open) {
      details.open = false;
      $("summary", details).focus();
    }
  });
  if (!paint && window.PerformanceObserver?.supportedEntryTypes?.includes("paint")) {
    const observer = new PerformanceObserver(list => {
      const entry = list.getEntries().find(e => e.name === fcp);
      if (!entry) return;
      render(entry.startTime);
      observer.disconnect();
    });
    observer.observe({ type: "paint", buffered: true });
  }
}
const timed = () => setTimeout(showTiming, 0);
if (document.readyState === "complete") timed();
else addEventListener("load", timed, { once: true });

// Mark only notices actually seen in a foreground tab. A burst of rows is one request.
if (page === "notifications" && "IntersectionObserver" in window) {
  const seen = new Set(), visible = new Set();
  const mark = later(async () => {
    if (document.hidden) return;
    const rows = [...visible].filter(row => row.isConnected && row.dataset.read && !seen.has(row.dataset.read));
    const ids = rows.map(row => Number(row.dataset.read));
    if (!ids.length) return;
    for (const id of ids) seen.add(String(id));
    try {
      await api("POST", "/notifications/read", { ids });
      await refresh("list,tabs,side,top");
    } catch (error) {
      for (const id of ids) seen.delete(String(id));
      report(error);
    }
  }, 650);
  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (entry.intersectionRatio >= 0.6) visible.add(entry.target);
      else visible.delete(entry.target);
    }
    mark();
  }, { threshold: 0.6 });
  function watchNotices() {
    observer.disconnect();
    visible.clear();
    for (const node of $$('a[data-read]:not([data-read=""])')) observer.observe(node);
  }
  document.addEventListener("patched", watchNotices);
  document.addEventListener("visibilitychange", mark);
  watchNotices();
}

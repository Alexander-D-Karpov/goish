// Small helpers that every page shares.
const russian = document.documentElement.lang === "ru" ? (await import("/js/ru.js")).default : {};

export const t = (key, ...args) => args.reduce((s, a) => s.replace(/%[sd]/, () => a), russian[key] || key);

export const $ = (selector, root = document) => root.querySelector(selector);
export const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];

export function make(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs)) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (value === true) node.setAttribute(name, "");
    else if (value !== false && value != null) node.setAttribute(name, value);
  }
  node.append(...children);
  return node;
}

export const icon = name => make("i", { class: `i i-${name}`, "aria-hidden": "true" });

export class Failure extends Error {
  constructor(status, body) {
    super(body?.message || t("The server does not answer. Check the connection and try again."));
    Object.assign(this, { status, code: body?.code || "network", fields: body?.fields || {}, details: body?.details || {} });
  }
}

export async function answer(request) {
  let res;
  try { res = await request; } catch { throw new Failure(0); }
  const type = res.headers.get("Content-Type") || "";
  const body = type.includes("json") ? await res.json().catch(() => null) : null;
  if (!res.ok) throw new Failure(res.status, body?.error);
  return { body, headers: res.headers };
}

// api calls the public REST API with the session of this page.
export async function api(method, path, body) {
  const headers = { Accept: "application/json", "X-CSRF-Token": document.body.dataset.csrf };
  if (body) headers["Content-Type"] = "application/json";
  if (method === "POST") headers["Idempotency-Key"] = crypto.randomUUID();
  return (await answer(fetch("/api/v1" + path, { method, headers, body: body && JSON.stringify(body) }))).body;
}

export function toast(text, action, run) {
  const box = $(".toasts");
  const node = make("div", { class: "toast" }, make("span", {}, text));
  if (action) node.append(make("button", { class: "btn", type: "button", onclick: () => { node.remove(); run(); } }, action));
  (document.querySelector("dialog[open]:last-of-type .toasts") || box).append(node);
  while (box.children.length > 3) box.firstChild.remove();
  setTimeout(() => node.remove(), action ? 9000 : 5000);
}

export function report(error) {
  if (error.code === "unauthorized") return void (location.href = "/login?next=" + encodeURIComponent(location.pathname + location.search));
  if (error.code === "fresh_login_required") return void (location.href = "/login?fresh=1&next=" + encodeURIComponent(location.pathname + location.search));
  toast(error.message);
}

export function open(dialog) {
  if (!dialog.isConnected) document.body.append(dialog);
  if (!dialog.open) dialog.showModal();
  return dialog;
}

export function shut(dialog) {
  dialog.close();
  if (dialog.dataset.once !== undefined) dialog.remove();
}

// choose shows a short question and resolves to the picked value or null.
export function choose(text, options) {
  return new Promise(done => {
    let picked = null;
    const pick = value => () => { picked = value; dialog.close(); };
    const buttons = options.map(([value, name, kind]) => make("button", { class: `btn ${kind || ""}`, type: "button", onclick: pick(value) }, name));
    const dialog = make("dialog", { class: "modal", style: "max-width: 460px" }, make("div", { class: "pop" }, make("div", { class: "body", style: "padding: 20px" }, make("p", {}, text), make("div", { class: "actions" }, ...buttons))));
    dialog.addEventListener("close", () => { dialog.remove(); done(picked); });
    open(dialog);
  });
}

export const sure = text => choose(text, [[true, t("Yes"), "primary"], [null, t("Cancel")]]);

// A form with a field called "id" hides its own id property, so ask for the attribute.
const idOf = node => node.getAttribute?.("id") || "";
const kept = new Set(["open", "aria-busy"]);

// morph changes only what differs, so focus, scroll and half-written text survive an update.
export function morph(from, to) {
  if (from.isEqualNode(to)) return;
  if (from.nodeName !== to.nodeName || idOf(from) !== idOf(to)) return from.replaceWith(to);
  if (from.nodeType !== Node.ELEMENT_NODE) return void (from.nodeValue !== to.nodeValue && (from.nodeValue = to.nodeValue));
  if (from.matches("dialog[open], [data-editor]:not([hidden]), [data-busy]")) return;
  // Keep the attached files and draft when only the panel activity changes.
  if (from.matches("form#composer") && from.dataset.draft === to.dataset.draft) return;
  // Answers are positional. Never move a draft onto a different set of questions.
  if (from.matches("form.feedback") && from.dataset.revision !== to.dataset.revision &&
      $$("textarea", from).some(field => field.value.trim())) {
    if (!$("[data-stale]", from)) {
      from.prepend(make("div", { class: "notice warn", role: "alert", "data-stale": true }, from.dataset.changed));
      $("button", from).disabled = true;
    }
    return;
  }
  for (const { name } of [...from.attributes]) if (!to.hasAttribute(name) && !kept.has(name)) from.removeAttribute(name);
  for (const { name, value } of to.attributes) if (!kept.has(name) && from.getAttribute(name) !== value) from.setAttribute(name, value);
  if (from === document.activeElement && from.matches("textarea, input")) return;
  children(from, to);
}

function children(from, to) {
  const known = new Map([...from.children].filter(idOf).map(n => [idOf(n), n]));
  let at = from.firstChild;
  for (const next of [...to.childNodes]) {
    let same = null;
    if (idOf(next)) same = known.get(idOf(next));
    else if (at && !idOf(at) && at.nodeName === next.nodeName) same = at;
    if (!same) { from.insertBefore(next, at); continue; }
    if (same === at) at = at.nextSibling;
    else from.insertBefore(same, at);
    morph(same, next);
  }
  while (at) {
    const gone = at;
    at = at.nextSibling;
    gone.remove();
  }
}

export function parse(html) {
  const box = document.createElement("template");
  box.innerHTML = html;
  return box.content;
}

export async function fetchParts(url, parts) {
  let res;
  try { res = await fetch(url, { headers: { "X-Part": parts } }); } catch { throw new Failure(0); }
  if (!res.ok) throw new Failure(res.status, { message: (await res.text()).trim() });
  return parse(await res.text());
}

// refresh asks for some fragments of the page and patches them by their IDs.
export const pageURL = () => history.state?.goishPanel?.origin || location.href;

export async function refresh(parts, url = pageURL()) {
  const fresh = await fetchParts(url, parts);
  for (const node of [...fresh.children]) {
    const old = document.getElementById(idOf(node));
    if (old) morph(old, node);
  }
  document.dispatchEvent(new CustomEvent("patched"));
}

// reload repeats the whole page but still touches only changed elements.
export async function reload() {
  let res;
  try { res = await fetch(pageURL()); } catch { throw new Failure(0); }
  if (document.body.dataset.leaving || $("form[data-go] [aria-busy=true]")) return;
  if (res.redirected || !res.ok) return location.reload();
  const page = new DOMParser().parseFromString(await res.text(), "text/html");
  for (const id of ["main", "part-side", "part-tabbar"]) {
    const [old, next] = [document.getElementById(id), page.getElementById(id)];
    if (old && next) morph(old, next);
  }
  document.dispatchEvent(new CustomEvent("patched"));
}

export async function copy(text) {
  try { await navigator.clipboard.writeText(text); toast(t("Copied")); } catch { toast(text); }
}

// copyFrom starts copying inside the click and fills in the text later, as Safari demands.
export async function copyFrom(url) {
  const text = fetch(url).then(async r => { if (!r.ok) throw new Error(t("Could not load the text")); return r.text(); });
  try {
    if (!window.ClipboardItem) throw new Error();
    await navigator.clipboard.write([new ClipboardItem({ "text/plain": text.then(v => new Blob([v], { type: "text/plain" })) })]);
  } catch { await navigator.clipboard.writeText(await text); }
}

export const store = {
  get(key) { try { return localStorage.getItem(key); } catch { return null; } },
  set(key, value) { try { value ? localStorage.setItem(key, value) : localStorage.removeItem(key); } catch { /* private mode */ } },
};

export function later(run, wait) {
  let timer;
  return (...args) => { clearTimeout(timer); timer = setTimeout(() => run(...args), wait); };
}

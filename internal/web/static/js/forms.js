// Forms work without scripts; here they stop reloading the page.
import { $, $$, answer, Failure, make, open, shut, toast, t, api, choose, sure, refresh, reload, report, parse, later, icon, store } from "/js/core.js";
import { current, pageParts } from "/js/live.js";
import { prepareAssignees } from "/js/assignee.js";

const pending = new WeakMap();

function clean(form) {
  $$("[aria-invalid]", form).forEach(n => n.removeAttribute("aria-invalid"));
  $$(".bad[data-auto-error]", form).forEach(n => n.remove());
}

function blame(form, error) {
  let shown = false;
  for (const [field, text] of Object.entries(error.fields)) {
    const input = [...form.elements].find(n => n.name && n.name.split(":")[0].split(".").pop() === field && n.type !== "hidden");
    if (!input) continue;
    input.setAttribute("aria-invalid", "true");
    (input.closest(".field") || input.parentElement).append(make("span", { class: "bad", "data-auto-error": true }, text));
    if (!shown) input.focus();
    shown = true;
  }
  if (!shown) report(error);
}

async function post(form, extra, submitter) {
  const body = new FormData(form, submitter);
  for (const [name, value] of Object.entries(extra)) body.set(name, value);
  if (!body.has("_key")) {
    if (!pending.has(form)) pending.set(form, crypto.randomUUID());
    body.set("_key", pending.get(form));
  }
  return answer(fetch(form.getAttribute("action"), { method: "POST", body, headers: { Accept: "application/json" } }));
}

// send repeats a command after the person answers a question of the server.
async function send(form, submitter, extra = {}) {
  try {
    return await post(form, extra, submitter);
  } catch (error) {
    if (!(error instanceof Failure)) throw error;
    if (error.code === "confirm_required") {
      if (!await sure(error.message)) return null;
      pending.delete(form);
      return send(form, submitter, { ...extra, [error.details.reason === "public" ? "confirm_public:b" : "confirm:b"]: "1" });
    }
    if (error.code === "stale_version" && form.dataset.conflict !== undefined) return conflict(form, submitter, extra, error);
    throw error;
  }
}

// conflict keeps the text of the person and shows what the other one wrote.
async function conflict(form, submitter, extra, error) {
  const ref = current()?.ref;
  if (!ref) throw error;
  const now = await api("GET", `/issues/${ref}`);
  const theirs = make("div", { class: "notice warn", style: "flex-direction: column" }, make("b", {}, error.message), make("div", { class: "diff", style: "max-height: 220px; overflow: auto; width: 100%" }, now.title + "\n\n" + now.body));
  $("[data-theirs]", form)?.remove();
  theirs.dataset.theirs = "";
  form.prepend(theirs);
  const answer = await choose(t("Someone changed this text while you were editing. Your text is kept in the form."), [["mine", t("Save my text"), "primary"], [null, t("Compare first")]]);
  form.elements._version.value = now.version;
  pending.delete(form);
  return answer ? send(form, submitter, extra) : null;
}

function busy(form, on) {
  $$("button", form).forEach(b => on ? b.setAttribute("aria-busy", "true") : b.removeAttribute("aria-busy"));
}

document.addEventListener("submit", async event => {
  const form = event.target, by = event.submitter;
  if (by?.dataset.sure && !by.dataset.asked) {
    event.preventDefault();
    if (await sure(by.dataset.sure)) {
      by.dataset.asked = "1";
      form.requestSubmit(by);
      delete by.dataset.asked;
    }
    return;
  }
  if (form.dataset.do === undefined || by?.hasAttribute("formaction")) return;
  event.preventDefault();
  if (form.dataset.confirm && !await sure(form.dataset.confirm)) return;
  clean(form);
  if (form.dataset.tree !== undefined) collectTree(form);
  if (form.dataset.tick !== undefined) by?.setAttribute("aria-checked", String(by.getAttribute("aria-checked") !== "true"));
  busy(form, true);
  try {
    const done = await send(form, by);
    if (done) {
      pending.delete(form);
      await after(form, done);
    }
  } catch (error) {
    if (!(error instanceof Failure)) console.error(error);
    if (form.classList.contains("assignment")) form.reset();
    blame(form, error);
    if (["stale_version", "changed_since"].includes(error.code) || form.dataset.tick !== undefined) refresh(pageParts(), current()?.url).catch(() => {});
  } finally {
    busy(form, false);
  }
});

async function after(form, { body, headers }) {
  const d = form.dataset;
  if (d.draft) store.set("draft:" + d.draft, "");
  if (d.toast) toast(d.toast);
  if (d.secret) showSecret(form, body);
  const next = headers.get("X-Next");
  if (d.report !== undefined) return void (location.href = body.key ? next : next.split("?")[0]);
  if (d.newIssue !== undefined) return createdIssue(form, body);
  if (d.go !== undefined && next) {
    document.body.dataset.leaving = "1";
    return void (location.href = next);
  }
  if (d.close !== undefined) form.closest("dialog") && shut(form.closest("dialog"));
  form.closest("details.menu-box")?.removeAttribute("open");
  if (d.reset !== undefined) {
    form.reset();
    form.querySelector("[data-chosen]")?.replaceChildren();
    if (d.keep !== undefined) $("input:not([type=hidden]):not([type=file]), textarea", form)?.focus();
  }
  if (d.editor !== undefined) form.hidden = true;
  if (d.nextReport !== undefined) return nextReport();
  const parts = d.parts || pageParts();
  if (d.reload !== undefined || !parts) return reload();
  await refresh(parts, current()?.url);
}

function createdIssue(form, body) {
  const another = $("[data-another]", form)?.checked;
  toast(t("%s created", body.key), t("View"), () => location.href = `/i/${body.key}`);
  if (another) {
    form.reset();
    $("[data-another]", form).checked = true;
    form.elements._key.value = crypto.randomUUID();
    return form.elements.title.focus();
  }
  const dialog = form.closest("dialog");
  if (!dialog) return void (location.href = `/i/${body.key}`);
  shut(dialog);
  const parts = pageParts();
  if (parts) refresh(parts).catch(() => {});
}

// nextReport keeps the queue where it was and opens the report that follows.
async function nextReport() {
  const url = new URL(location.href);
  if (!url.pathname.startsWith("/inbox")) return refresh(pageParts());
  url.pathname = "/inbox";
  history.pushState({}, "", url);
  $(".split")?.classList.replace("open", "pick");
  await refresh("queue,tabs,detail,side", url.href);
}

function showSecret(form, body) {
  const place = form.querySelector("[data-secret-here]") || $("[data-secret-here]");
  const box = $("#secret-box").content.cloneNode(true);
  const value = body[form.dataset.secret];
  if (!place || !value) return;
  $("[data-say]", box).textContent = form.dataset.say || t("Copy it now, it is not shown again.");
  $("[data-secret]", box).textContent = form.dataset.hook === undefined ? value : `${t("Address")}: ${body.webhook_url}\n${t("Secret")}:  ${value}\n${t("Events")}:  push, pull request, release, status`;
  $("[data-copy-secret]", box).addEventListener("click", () => navigator.clipboard.writeText(value).then(() => toast(t("Copied"))));
  place.replaceChildren(box);
  place.dataset.busy = "";
  place.scrollIntoView({ block: "center" });
}

// collectTree sends the plan as the person left it: renamed, without unchecked lines and their children.
function collectTree(form) {
  const nodes = $$("[data-node]", form).map(li => ({ ...JSON.parse(li.dataset.node), title: $("input:not([type=checkbox])", li).value, keep: $("input[type=checkbox]", li).checked }));
  const dropped = new Set(nodes.filter(n => !n.keep).map(n => n.ref));
  for (const n of nodes) if (dropped.has(n.parent)) dropped.add(n.ref);
  const kept = nodes.filter(n => !dropped.has(n.ref)).map(({ keep, ...n }) => ({ ...n, blocked_by: (n.blocked_by || []).filter(r => !dropped.has(r)) }));
  form.elements["items:tree"].value = JSON.stringify(kept);
}

document.addEventListener("change", event => {
  const input = event.target, form = input.form;
  if (form?.hasAttribute("data-convert") && input.name === "project") {
    const label = form.querySelector("[data-public-warning]");
    const checkbox = label.querySelector("input");
    const isPublic = input.selectedOptions[0]?.dataset.visibility === "public";
    label.hidden = !isPublic;
    checkbox.required = isPublic;
    checkbox.checked = false;
  }
  if (form?.dataset.auto !== undefined) return form.requestSubmit();
  if (input.dataset.files !== undefined) {
    const list = form.querySelector("[data-chosen]");
    list?.replaceChildren(...[...input.files].map(f => make("span", { class: "file" }, icon("clip"), f.name)));
  }
  if (input.dataset.projectSwitch !== undefined) switchProject(input);
  if (form) depend(form);
});

async function switchProject(select) {
  const old = select.form, words = { title: old.elements.title.value, body: old.elements.body.value };
  const dialog = old.closest("dialog");
  if (!dialog) return void (location.href = select.value);
  const next = await load(select.value, "modal");
  dialog.replaceChildren(...next.children);
  prepareAssignees(dialog);
  const form = $("form", dialog);
  form.elements.title.value = words.title;
  form.elements.body.value = words.body;
}

export async function load(url, part) {
  const res = await fetch(url, { headers: { "X-Part": part } });
  if (!res.ok) throw new Failure(res.status, { message: (await res.text()).trim(), code: res.status === 401 ? "unauthorized" : "" });
  return parse(await res.text()).firstElementChild;
}

// depend shows fields that belong to one choice, for example the main issue of a duplicate.
export function depend(form) {
  for (const box of $$("[data-when]", form)) {
    const at = box.dataset.when.lastIndexOf("=");
    box.hidden = new FormData(form).get(box.dataset.when.slice(0, at)) !== box.dataset.when.slice(at + 1);
  }
}

const saveDraft = later(form => store.set("draft:" + form.dataset.draft, (form.elements.text || form.elements.body)?.value), 400);

document.addEventListener("input", event => {
  const input = event.target, form = input.form;
  if (form?.dataset.draft) saveDraft(form);
  if (input.dataset.similar) similar(input);
  if (input.dataset.keyFrom !== undefined) {
    const key = form.querySelector("[data-key-to]");
    if (!key.dataset.touched) key.value = input.value.toUpperCase().replace(/[^A-Z0-9]/g, "").replace(/^[0-9]+/, "").slice(0, 8);
  }
  if (input.dataset.keyTo !== undefined) input.dataset.touched = "1";
});

const similar = later(async input => {
  const list = input.form.querySelector("[data-similar-list]");
  if (input.value.trim().length < 8) return void (list.hidden = true);
  const { items } = await api("GET", `/projects/${input.dataset.similar}/similar?q=${encodeURIComponent(input.value.slice(0, 300))}`).catch(() => ({ items: [] }));
  const rows = items.slice(0, 4).map(i => make("li", { style: "flex-wrap: wrap" }, make("a", { class: "stub", href: `/i/${i.key}`, target: "_blank" }, i.key), make("span", { class: "grow", style: "min-width: 200px" }, i.title), make("span", { class: "muted" }, t(i.status)),
    make("button", { class: "btn small", type: "button", onclick: e => follow(e.target, i.key) }, icon("bell"), t("Follow"))));
  list.querySelector("ul")?.remove();
  if (rows.length) list.append(make("ul", { class: "items" }, ...rows));
  list.hidden = !rows.length;
}, 450);

async function follow(button, key) {
  try {
    await api("PUT", `/issues/${key}/subscription`);
    button.replaceWith(make("span", { class: "tag ok" }, t("Following")));
  } catch (error) { report(error); }
}

export function prepare(root = document) {
  prepareAssignees(root);
  for (const form of $$("form[data-draft]", root)) {
    const field = form.elements.text || form.elements.body, draft = store.get("draft:" + form.dataset.draft);
    if (field && !field.value && draft) field.value = draft;
  }
  $$("form", root).forEach(depend);
  $$("[data-zone]", root).forEach(n => n.value = Intl.DateTimeFormat().resolvedOptions().timeZone);
  const zones = $("#zones", root);
  if (zones && !zones.children.length && Intl.supportedValuesOf) zones.append(...Intl.supportedValuesOf("timeZone").map(z => make("option", { value: z })));
}

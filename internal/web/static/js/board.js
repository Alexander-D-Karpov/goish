// Drag and drop on Pointer Events, with a menu for people who do not drag.
import { $, $$, api, choose, icon, make, open, parse, refresh, report, shut, store, sure, t, toast, Failure, pageURL } from "/js/core.js";
import { onEvent } from "/js/live.js";
import { panel } from "/js/app.js";

const board = () => $("#part-board");
const personal = () => board().dataset.board === "me";
const column = id => $(`[data-col="${id}"]`);
const cards = col => $$(".card:not(.lifted)", col);
const wide = matchMedia("(min-width: 720px)");

const foldKey = () => `folds:${new URL(pageURL()).pathname}`;
const unfolded = () => new Set((store.get(foldKey()) || "").split(",").filter(Boolean));

function applyFolds() {
  const shown = unfolded();
  for (const rail of $$("[data-rail]")) {
    const on = shown.has(rail.dataset.rail);
    rail.setAttribute("aria-expanded", String(on));
    column(rail.dataset.rail)?.classList.toggle("folded", !on);
  }
}

function fold(id, on) {
  const shown = unfolded();
  on ? shown.add(id) : shown.delete(id);
  store.set(foldKey(), [...shown].join(","));
  applyFolds();
}

function showTab(id) {
  $$(".col").forEach(c => c.classList.toggle("shown", c.dataset.col === id));
  $$("[data-tab]").forEach(a => a.dataset.tab === id ? a.setAttribute("aria-current", "true") : a.removeAttribute("aria-current"));
}

function count(id, change, exact) {
  for (const n of $$(`[data-total="${id}"]`)) n.textContent = exact ?? Math.max(0, Number(n.textContent) + change);
  const col = column(id), limit = Number(col?.dataset.limit);
  if (limit) col.classList.toggle("full", Number($("[data-total]", col).textContent) >= limit);
}

let drag = null;
const waiting = new Set();

// patch asks for one card and puts it where the server says it belongs.
async function patch(id) {
  if (drag) return void waiting.add(id);
  const d = board().dataset, q = new URLSearchParams(d.query);
  q.set("view", d.board);
  q.set("mode", d.mode);
  if (d.all) q.set("all_done", "1");
  const place = await fetch(`/parts/card/${id}?${q}`).then(r => r.ok ? r.json() : null).catch(() => null);
  if (!place) return;
  if (drag) return void waiting.add(id);
  const old = document.getElementById(`card-${id}`), was = old?.closest("[data-col]")?.dataset.col;
  if (was && (place.gone || was !== place.column)) count(was, -1);
  if (place.gone) return void old?.remove();
  count(place.column, 0, place.total);
  const work = $(`[data-col="${place.column}"] [data-work]`);
  if (work) work.textContent = place.work;
  const list = column(place.column)?.querySelector(".cards");
  // Another tab may have added the destination since this board was loaded.
  if (!list) return refresh("board,tabs").catch(report);
  const next = parse(place.html).firstElementChild;
  if (old && was === place.column && old.isEqualNode(next) && settled(old, place.order)) return;
  old?.remove();
  const at = place.order.indexOf(id);
  const after = place.order.slice(at + 1).map(o => document.getElementById(`card-${o}`)).find(n => n && list.contains(n));
  const more = $("[data-more]", list);
  if (!after && more && at > cards(list).length) return;
  list.insertBefore(next, after || more);
  next.classList.add("flash");
}

function settled(card, order) {
  const next = card.nextElementSibling?.dataset.id;
  return (order[order.indexOf(card.dataset.id) + 1] || undefined) === next;
}

const queue = new Map();
onEvent(event => {
  if (event.kind !== "issue" || !event.issue) return false;
  if (!personal() && event.project && event.project !== document.body.dataset.project) return true;
  clearTimeout(queue.get(event.issue));
  queue.set(event.issue, setTimeout(() => { queue.delete(event.issue); patch(event.issue); }, 120));
  return !$("dialog.panel[open]");
});

const place = card => ({ col: card.closest("[data-col]").dataset.col, next: card.nextElementSibling?.matches(".card") ? card.nextElementSibling : null });

function put(card, col, next) {
  const list = $(".cards", column(col));
  list.insertBefore(card, next && list.contains(next) ? next : $("[data-more]", list));
}

function position(card) {
  const up = card.previousElementSibling, down = card.nextElementSibling;
  if (up?.matches(".card")) return { after_id: up.dataset.id };
  if (down?.matches(".card")) return { before_id: down.dataset.id };
  return { edge: "first" };
}

// save sends the move; a question of the server becomes a dialog and a refusal returns the card.
async function save(card, from, extra = {}, quiet = false) {
  const to = card.closest("[data-col]"), ref = card.dataset.ref, spot = position(card);
  card.classList.add("saving");
  try {
    let out;
    if (personal() && from.col === to.dataset.col) out = await api("POST", `/me/plan/${ref}/reorder`, spot);
    else {
      const where = personal() ? { group: to.dataset.group, source_view: "personal", plan_position: spot } : { status_id: to.dataset.col, position: spot };
      if (extra.status_id) delete where.group;
      out = await api("POST", `/issues/${ref}/move`, { version: Number(card.dataset.version), ...where, ...extra });
    }
    if (out.version) card.dataset.version = out.version;
    if (from.col !== to.dataset.col && !quiet) toast(t("%s moved to %s", ref, to.dataset.name), t("Undo"), () => undo(card, from));
  } catch (error) {
    if (error.code === "confirm_required" && await sure(error.message)) return save(card, from, { ...extra, confirm: true }, quiet);
    if (error.code === "choose_column") {
      const id = await choose(error.message, [...error.details.columns.map(c => [c.id, t(c.name)]), [null, t("Cancel"), "plain"]]);
      if (id) return save(card, from, { ...extra, status_id: id }, quiet);
    } else if (error.code !== "confirm_required") report(error);
    back(card, from);
    if (error instanceof Failure && ["conflict", "stale_version"].includes(error.code)) patch(card.dataset.id);
  } finally {
    card.classList.remove("saving");
  }
}

function back(card, from) {
  const now = card.closest("[data-col]").dataset.col;
  if (now !== from.col) { count(now, -1); count(from.col, 1); }
  put(card, from.col, from.next);
}

function relocate(card, col, next) {
  const from = place(card);
  if (from.col === col && (next === card || next === from.next)) return;
  if (from.col !== col) { count(from.col, -1); count(col, 1); }
  put(card, col, next);
  return from;
}

function undo(card, from) {
  const live = document.getElementById(card.id);
  if (!live) return refresh("board,tabs");
  const was = relocate(live, from.col, from.next);
  if (was) save(live, was, {}, true);
}

function start(e, card) {
  const box = card.getBoundingClientRect(), lifted = card.cloneNode(true);
  lifted.removeAttribute("id");
  lifted.classList.add("lifted");
  lifted.style.width = `${box.width}px`;
  const hint = make("div", { class: "hintbar", hidden: true });
  document.body.append(lifted, hint);
  card.classList.add("ghost");
  board().classList.add("moving");
  drag = { card, lifted, hint, dx: e.clientX - box.left, dy: e.clientY - box.top, x: e.clientX, y: e.clientY, line: make("div", { class: "drop" }), target: null, hover: 0 };
  frame();
}

// frame runs once per screen refresh: moves the copy, scrolls at the edges and finds the place under the pointer.
function frame() {
  if (!drag) return;
  const { lifted, x, y, dx, dy } = drag;
  lifted.style.left = `${x - dx}px`;
  lifted.style.top = `${y - dy}px`;
  const edge = 70, area = board();
  const scroller = wide.matches ? document.elementFromPoint(x,y)?.closest(".col") : window;
  const top = wide.matches ? area.getBoundingClientRect().top : 0;
  if (y < top + edge) scroller?.scrollBy(0, -14); else if (y > innerHeight - edge) scroller?.scrollBy(0, 14);
  const box = area.getBoundingClientRect();
  if (x < box.left + edge) area.scrollLeft -= 12; else if (x > box.right - edge) area.scrollLeft += 12;
  aim(x, y);
  drag.raf = requestAnimationFrame(frame);
}

function aim(x, y) {
  const under = document.elementFromPoint(x, y), rail = under?.closest?.("[data-rail]"), tab = under?.closest?.("[data-tab]");
  if (tab && !wide.matches) {
    if (drag.tab !== tab) { drag.tab = tab; drag.hover = performance.now(); }
    if (performance.now() - drag.hover > 350) showTab(tab.dataset.tab);
    return;
  }
  drag.tab = null;
  const col = under?.closest?.("[data-col]") || (rail && column(rail.dataset.rail));
  $$(".col.over, .rail.over").forEach(n => n !== col && n !== rail && n.classList.remove("over"));
  if (!col) { drag.target = null; drag.line.remove(); drag.hint.hidden = true; return; }
  (rail || col).classList.add("over");
  const next = rail ? cards(col)[0] || null : cards(col).filter(c => c !== drag.card).find(c => { const b = c.getBoundingClientRect(); return y < b.top + b.height / 2; }) || null;
  const list = $(".cards", col), before = next || $("[data-more]", list);
  if (drag.line.parentElement !== list || drag.line.nextElementSibling !== before) list.insertBefore(drag.line, before);
  drag.target = { col: col.dataset.col, next };
  drag.hint.hidden = false;
  drag.hint.textContent = t("Move to %s", col.dataset.name);
  drag.hint.style.left = `${drag.x - drag.dx}px`;
  drag.hint.style.top = `${drag.y - drag.dy - 38}px`;
}

function finish(drop) {
  const { card, lifted, hint, line, target, raf } = drag;
  cancelAnimationFrame(raf);
  lifted.remove(); hint.remove(); line.remove();
  card.classList.remove("ghost");
  board().classList.remove("moving");
  $$(".over").forEach(n => n.classList.remove("over"));
  drag = null;
  if (drop && target) {
    const from = relocate(card, target.col, target.next);
    if (from) save(card, from);
  }
  for (const id of waiting) patch(id);
  waiting.clear();
}

let press = null, dropped = false;
addEventListener("pointerdown", e => {
  const card = e.target.closest?.(".board .card");
  if (!card || !board().dataset.edit || e.button !== 0 || e.target.closest("button")) return;
  press = { card, x: e.clientX, y: e.clientY, touch: e.pointerType !== "mouse" };
  if (press.touch) press.timer = setTimeout(() => { if (press) { navigator.vibrate?.(12); start(e, card); } }, 320);
});
addEventListener("pointermove", e => {
  if (drag) { drag.x = e.clientX; drag.y = e.clientY; return; }
  if (!press) return;
  const far = Math.hypot(e.clientX - press.x, e.clientY - press.y);
  if (press.touch) { if (far > 9) { clearTimeout(press.timer); press = null; } }
  else if (far > 5) start(e, press.card);
});
const release = drop => () => {
  clearTimeout(press?.timer);
  press = null;
  if (!drag) return;
  finish(drop);
  dropped = true;
  setTimeout(() => dropped = false, 60);
};
addEventListener("click", e => { if (dropped) { e.preventDefault(); e.stopPropagation(); } }, true);
addEventListener("pointerup", release(true));
addEventListener("pointercancel", release(false));
addEventListener("touchmove", e => drag && e.preventDefault(), { passive: false });
addEventListener("contextmenu", e => (drag || press?.touch) && e.preventDefault());
addEventListener("dragstart", e => e.target.closest?.(".card") && e.preventDefault());
addEventListener("keydown", e => { if (e.key === "Escape" && drag) { e.preventDefault(); e.stopPropagation(); finish(false); } }, true);

function moveMenu(card) {
  const from = place(card), ref = card.dataset.ref;
  const go = (col, first) => () => {
    shut(dialog);
    const list = cards(column(col)).filter(c => c !== card), was = relocate(card, col, first ? list[0] || null : null);
    if (was) save(card, was);
  };
  const rows = $$("[data-col]").map(c => make("div", { class: "row" }, make("button", { class: "btn grow", type: "button", "aria-pressed": String(c.dataset.col === from.col), onclick: go(c.dataset.col, true) }, c.dataset.name), make("button", { class: "btn", type: "button", onclick: go(c.dataset.col, false) }, t("To the end"))));
  const dialog = make("dialog", { class: "modal", "data-once": true, style: "max-width: 440px", "aria-label": t("Move %s", ref) }, make("div", { class: "pop" }, make("div", { class: "bar" }, make("h1", {}, t("Move %s", ref)), make("span", { class: "grow" }), make("button", { class: "btn plain icon", type: "button", "data-shut": true, "aria-label": t("Close") }, icon("x"))), make("div", { class: "body" }, ...rows)));
  dialog.addEventListener("close", () => $("[data-move]", card)?.focus());
  open(dialog);
}

document.addEventListener("click", async e => {
  const get = name => e.target.closest?.(`[data-${name}]`);
  const rail = get("rail"), unfold = get("fold"), tab = get("tab"), move = get("move"), more = get("more");
  if (rail) return fold(rail.dataset.rail, true);
  if (unfold) return fold(unfold.dataset.fold, false);
  if (tab) { e.preventDefault(); return showTab(tab.dataset.tab); }
  if (move) return moveMenu(move.closest(".card"));
  if (more) return nextCards(more);
  const card = e.target.closest?.(".board .card");
  if (card && wide.matches && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.button === 0) { e.preventDefault(); panel(card.dataset.ref); }
});

async function nextCards(button) {
  const d = board().dataset, col = button.closest("[data-col]").dataset.col, q = new URLSearchParams(d.query);
  q.set("cursor", button.dataset.more);
  if (d.all) q.set("all_done", "1");
  if (personal()) q.set("mode", d.mode); else q.set("board", document.body.dataset.key);
  button.setAttribute("aria-busy", "true");
  const res = await fetch(`/parts/column/${col}?${q}`).catch(() => null);
  if (!res?.ok) return button.removeAttribute("aria-busy");
  const fresh = [...parse(await res.text()).children].filter(n => !n.id || !document.getElementById(n.id));
  button.replaceWith(...fresh);
}

document.addEventListener("keydown", e => {
  const card = document.activeElement?.closest?.(".card");
  if (card && e.code === "KeyM" && !e.ctrlKey && !e.metaKey && board().dataset.edit) { e.preventDefault(); moveMenu(card); }
});

document.addEventListener("patched", applyFolds);
applyFolds();

function syncRail() {
  const area = board(), rail = $("#part-scroll");
  if (!area || !rail) return;
  const end = area.scrollWidth - area.clientWidth;
  rail.hidden = !wide.matches || end <= 1;
  if (rail.hidden) return;
  const slider = $("input", rail);
  slider.max = end;
  slider.value = area.scrollLeft;
  rail.firstElementChild.disabled = area.scrollLeft <= 1;
  rail.lastElementChild.disabled = area.scrollLeft >= end - 1;
}

document.addEventListener("input", e => {
  if (e.target.matches("#part-scroll input")) board().scrollLeft = e.target.valueAsNumber;
});
document.addEventListener("click", e => {
  const button = e.target.closest("[data-scroll-by]");
  if (button) board().scrollBy({ left: Number(button.dataset.scrollBy) * ($(".col:not(.folded)")?.clientWidth || 230), behavior: "smooth" });
  if (e.target.closest("[data-fold], [data-rail]")) requestAnimationFrame(syncRail);
});
board().addEventListener("scroll", syncRail, { passive:true });
new ResizeObserver(syncRail).observe(board());
document.addEventListener("patched", syncRail);
syncRail();

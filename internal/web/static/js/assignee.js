// Keep the native select as the submitted value and as the no-script control.
// Search text has no name and never submits the auto-saving issue form.
import { $, $$, icon, make, t } from "/js/core.js";

let serial = 0;

function avatar(option) {
  if (!option.dataset.id) return icon("search");
  return make("span", { class: "who" }, make("img", {
    src: "/avatar/" + option.dataset.id, alt: "", width: 22, height: 22, loading: "lazy",
  }));
}

function enhance(box) {
  const select = $("select", box);
  const id = "assignees-" + ++serial;
  // A live refresh may reuse a select with a previously edited value.
  if (select.form.classList.contains("assignment")) {
    select.selectedIndex = Math.max(0, [...select.options].findIndex(o => o.defaultSelected));
  }
  const label = select.getAttribute("aria-label");
  const input = make("input", { type: "text", role: "combobox", "aria-label": label,
    "aria-autocomplete": "list", "aria-controls": id, autocomplete: "off", spellcheck: "false", autocapitalize: "none" });
  const mark = make("span", { class: "assignee-mark", "aria-hidden": "true" });
  const clear = make("button", { type: "button", title: t("Remove assignee"), "aria-label": t("Remove assignee") }, icon("x"));
  const list = make("div", { class: "assignee-results", id, role: "listbox", "aria-label": label, hidden: true });
  const empty = make("div", { class: "muted", role: "status" }, t("No matching members"));
  const field = make("div", { class: "input assignee-input" }, mark, input, clear);
  const options = [...select.options];
  const nobody = options.shift();
  const me = document.body.dataset.user;
  options.sort((a, b) => Number(b.dataset.id === me) - Number(a.dataset.id === me));
  options.push(nobody);
  let active = -1, rows = [];

  function display() {
    const current = select.selectedOptions[0] || nobody;
    input.value = current === nobody ? "" : current.value;
    input.placeholder = nobody.text;
    mark.replaceChildren(avatar(current));
    clear.hidden = current === nobody;
  }

  function close() {
    window.visualViewport?.removeEventListener("resize", position);
    list.hidden = true;
    delete box.dataset.busy;
    input.setAttribute("aria-expanded", "false");
    input.removeAttribute("aria-activedescendant");
    list.replaceChildren();
    rows = [];
    display();
  }

  function choose(option) {
    const changed = select.value !== option.value;
    select.value = option.value;
    if (document.activeElement === input) input.blur();
    else close();
    if (changed) select.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function highlight(index) {
    rows[active]?.classList.remove("highlight");
    active = index;
    const row = rows[index];
    if (!row) return input.removeAttribute("aria-activedescendant");
    row.classList.add("highlight");
    input.setAttribute("aria-activedescendant", row.id);
    row.scrollIntoView({ block: "nearest" });
  }

  function position() {
    const rect = box.getBoundingClientRect();
    const viewport = window.visualViewport;
    const above = rect.top - (viewport?.offsetTop || 0);
    const below = (viewport?.height || innerHeight) - above - rect.height;
    list.classList.toggle("above", below < 258 && above > below);
    list.style.maxHeight = Math.max(96, Math.min(252, Math.max(above, below) - 14)) + "px";
  }

  function filter() {
    const words = input.value.trim().toLowerCase().replace(/^@/, "").split(/\s+/);
    rows = [];
    for (const option of options) {
      const name = option.dataset.name || "";
      const matches = (option.text + " " + name).toLowerCase();
      if (!words.every(word => matches.includes(word))) continue;
      const selected = option.selected;
      const title = option.text + (me && option.dataset.id === me ? " (" + t("me") + ")" : "");
      const text = make("span", { class: "cut" }, title);
      if (name && name !== option.text) text.append(make("small", { class: "cut" }, name));
      const row = make("div", { id: id + "-" + option.index, role: "option", "aria-selected": String(selected),
        onclick: () => choose(option) }, option === nobody ? icon("x") : avatar(option), text);
      if (selected) row.append(icon("check"));
      rows.push(row);
    }
    list.replaceChildren(...(rows.length ? rows : [empty]));
    list.scrollTop = 0;
    highlight(words[0] && rows.length ? 0 : rows.findIndex(row => row.getAttribute("aria-selected") === "true"));
  }

  function open() {
    if (!list.hidden) return;
    box.dataset.busy = "";
    input.value = "";
    input.placeholder = t("Name or login");
    input.setAttribute("aria-expanded", "true");
    mark.replaceChildren(icon("search"));
    list.hidden = false;
    position();
    window.visualViewport?.addEventListener("resize", position);
    filter();
  }

  // Keep focus on the input until an option has been picked, including on touch.
  list.addEventListener("mousedown", e => e.preventDefault());
  clear.addEventListener("mousedown", e => e.preventDefault());
  clear.addEventListener("click", () => choose(nobody));
  field.addEventListener("click", e => { if (!clear.contains(e.target)) input.focus(); });
  input.addEventListener("focus", open);
  input.addEventListener("blur", close);
  input.addEventListener("change", e => e.stopPropagation());
  input.addEventListener("input", filter);
  input.addEventListener("keydown", e => {
    if (e.isComposing || !["ArrowUp", "ArrowDown", "Enter", "Escape"].includes(e.key)) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") return input.blur();
    if (e.key === "Enter") return rows[active]?.click();
    if (rows.length) highlight((active + (e.key === "ArrowUp" ? -1 : 1) + rows.length) % rows.length);
  });
  select.onchange = display;
  select.hidden = true;
  box.append(field, list);
  close();
}

export function prepareAssignees(root = document) {
  for (const box of $$(".assignee", root)) if (!$(".assignee-input", box)) enhance(box);
}

document.addEventListener("patched", () => prepareAssignees());
document.addEventListener("reset", e => {
  const fields = $$(".assignee select", e.target);
  queueMicrotask(() => fields.forEach(select => select.dispatchEvent(new Event("change"))));
});

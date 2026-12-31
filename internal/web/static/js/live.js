// One stream of events tells the page what changed; the page asks only for that fragment.
import { $, $$, make, refresh, reload, later, t, icon } from "/js/core.js";

const parts = {
  plan: "sub,board,tabs", "project-board": "board,tabs", issue: "head,text,agent,body,props,log,dialogs", epic: "head,text,agent,tree,criteria,props,log,dialogs", inbox: "queue,tabs,detail",
  notifications: "list,tabs", held: "list,tabs", ideas: "list", roadmap: "list", project: "numbers,activity", assigned: "list", issues: "list", "project-issues": "list", "project-public": "list", chat: "talk", codex: "state", memory: "list", "memory-entry": "entry", "agent-runs": "runs",
};

const page = document.body.dataset.page;

// current is the issue the person looks at: a side panel wins over the page below it.
export function current() {
  const node = $("dialog.panel[open]") || $("[data-issue]");
  if (!node?.dataset.ref) return null;
  return { id: node.dataset.issue, ref: node.dataset.ref, panel: node.matches("dialog"), url: node.matches("dialog") ? `/i/${node.dataset.ref}` : location.href };
}

export const pageParts = () => $("dialog.panel[open]") ? "inside,dialogs" : parts[page] || "";

const listeners = [];
export const onEvent = run => listeners.push(run);

const redraw = later(names => refresh(names).catch(() => {}), 350);
const side = later(() => refresh("side").catch(() => {}), 1200);

const issueChanged = later(() => {
  const now = current();
  if (now) refresh(pageParts(), now.url).catch(() => {});
}, 200);

// worked follows the steps of the agent without touching the rest of the page.
const worked = later(() => {
  const now = current();
  if (now) refresh("agent", now.url).catch(() => {});
}, 150);

function handle(event) {
  if (listeners.some(run => run(event))) return;
  switch (event.kind) {
    case "issue":
      if (current()?.id === event.issue) issueChanged();
      else if (page === "inbox") redraw("queue,tabs");
      else if (!["issue", "epic", "plan", "project-board"].includes(page) && parts[page] && page !== "chat" && page !== "codex") redraw(parts[page]);
      if (["reported", "accepted", "rejected", "returned"].includes(event.change)) side();
      break;
    case "agent":
      if (page === "agent-runs") redraw("runs");
      else if (current()?.id === event.issue) worked();
      break;
    case "memory":
      if (page === "memory" || page === "memory-entry") redraw(parts[page]);
      break;
    case "notification":
      side();
      if (page === "notifications") redraw("list,tabs");
      break;
    case "idea":
      if (page === "ideas") redraw("list");
      break;
    case "access":
    case "reset":
    case "project":
      reload().catch(() => {});
  }
}

export function connect() {
  const source = new EventSource("/api/v1/events");
  source.onmessage = message => handle(JSON.parse(message.data));
  source.onerror = () => { if (source.readyState === EventSource.CLOSED) setTimeout(connect, 5000 + Math.random() * 5000); };
}

function network() {
  $(".offline")?.remove();
  if (!navigator.onLine) $("#main").prepend(make("div", { class: "notice warn offline", role: "status" }, icon("block"), make("span", {}, t("You are offline. Reading works, changes wait until the connection returns."))));
}
addEventListener("online", network);
addEventListener("offline", network);
network();

setInterval(() => $$("[data-since]").forEach(n => n.textContent = t("%s s", Math.max(0, Math.round(Date.now() / 1000 - n.dataset.since)))), 1000);

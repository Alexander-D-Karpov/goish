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

const redraw = later(names => refresh(names).catch(() => reload().catch(() => {})), 250);
const full = later(() => {
  reload().catch(() => {});
  if ($("dialog.panel[open]")) issueChanged();
}, 240);
const side = later(() => refresh(["inbox", "notifications", "held"].includes(page) ? "side,tabs" : "side").catch(() => {}), 1200);

const issueChanged = later(() => {
  const now = current();
  if (now) refresh(pageParts(), now.url).catch(error => {
    if ([401, 403, 404].includes(error.status)) {
      if (now.panel) $("dialog.panel[open]")?.close();
      else location.reload();
    }
  });
}, 200);

// worked follows the steps of the agent without touching the rest of the page.
const worked = later(() => {
  const now = current();
  if (now) refresh("agent", now.url).catch(() => {});
}, 150);

function handle(event) {
  if (event.kind === "issue" && document.body.dataset.user && ["created","reported","accepted","rejected","returned","status","hidden","restored"].includes(event.change)) side();
  if (listeners.some(run => run(event))) return;
  const related = !event.project || !document.body.dataset.project || event.project === document.body.dataset.project;
  switch (event.kind) {
    case "issue":
      if (!related) break;
      if (current()?.id === event.issue || page === "epic") issueChanged();
      if (["project","project-public","release","releases","catalog","projects","favorites","search","members","history","report-sent"].includes(page)) full();
      else if (page === "inbox") redraw("queue,tabs,detail");
      else if (["assigned","issues","project-issues","roadmap"].includes(page)) redraw(parts[page]);
      break;
    case "agent":
      if (page === "agent-runs") redraw("runs");
      else if (page === "codex") redraw("state");
      else if (current()?.id === event.issue) worked();
      break;
    case "memory":
      if (page === "memory" || page === "memory-entry") redraw(parts[page]);
      break;
    case "triage":
      if (page === "inbox") redraw("queue,tabs,detail,side");
      else side();
      break;
    case "notification":
      if (page === "notifications") redraw("list,tabs,side,top");
      else if (page === "inbox") redraw("queue,tabs,detail,side");
      else side();
      break;
    case "idea":
      if (page === "ideas") redraw("list");
      else if (page === "idea") full();
      break;
    case "personal":
      side();
      if (["plan", "favorites", "projects", "issue", "epic"].includes(page)) full();
      break;
    case "access":
    case "reset":
      full();
      break;
    case "project":
      if (document.body.dataset.user) side();
      if (related && !["chat","settings","token","report","issue-new","login"].includes(page)) full();
  }
}

// Continue from the last received sequence even when a proxy blocks upgrades.
let cursor = "", stream, retry, stopped = false, failures = 0;
function receive(seq, event) {
  if (seq) cursor = seq;
  failures = 0;
  handle(event);
}
export function connect() {
  if (stopped || stream) return;
  const since = cursor ? "?since=" + encodeURIComponent(cursor) : "";
  if (failures >= 2 || !window.WebSocket) {
    const source = stream = new EventSource("/api/v1/events" + since);
    source.onmessage = message => receive(message.lastEventId, JSON.parse(message.data));
    source.onerror = () => {
      if (source.readyState === EventSource.CLOSED) reconnect(source);
    };
    return;
  }
  const url = new URL("/api/v1/events/ws" + since, location.href);
  url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
  const socket = stream = new WebSocket(url);
  const timer = setTimeout(() => { if (socket.readyState === 0) socket.close(); }, 6000);
  socket.onmessage = message => {
    const { seq, event } = JSON.parse(message.data);
    receive(seq, event);
  };
  socket.onclose = () => { clearTimeout(timer); reconnect(socket); };
}
function reconnect(old) {
  if (stream !== old) return;
  stream = null;
  failures++;
  if (!stopped) retry = setTimeout(connect, Math.min(10000, 550 * failures) + Math.random() * 400);
}
addEventListener("pagehide", () => {
  stopped = true;
  clearTimeout(retry);
  stream?.close();
  stream = null;
});
addEventListener("pageshow", () => {
  if (stopped) { stopped = false; connect(); }
});

function network() {
  $(".offline")?.remove();
  if (!navigator.onLine) $("#main").prepend(make("div", { class: "notice warn offline", role: "status" }, icon("block"), make("span", {}, t("You are offline. Reading works, changes wait until the connection returns."))));
}
addEventListener("online", network);
addEventListener("offline", network);
network();

setInterval(() => $$("[data-since]").forEach(n => n.textContent = t("%s s", Math.max(0, Math.round(Date.now() / 1000 - n.dataset.since)))), 1000);

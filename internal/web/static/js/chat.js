// Chat with Codex: plain text in, issues out.
import { $, api, fetchParts, morph, report, sure, t } from "/js/core.js";
import { onEvent } from "/js/live.js";

const talk = $(".talk"), form = $("#say");
const thread = () => talk.dataset.thread;

const box = $("#part-talk"), latest = $(".latest", talk);
let following = true;
function track() {
  following = box.scrollHeight - box.scrollTop - box.clientHeight < 36;
  latest.hidden = following;
}
function bottom() {
  box.scrollTop = box.scrollHeight;
  track();
}
box.addEventListener("scroll", track, { passive: true });
latest.addEventListener("click", bottom);
new ResizeObserver(() => following ? bottom() : track()).observe(box);

// A reply can expand above the message being read, including while fetching.
function patch(next, force) {
  const follow = force || following;
  const top = box.getBoundingClientRect().top;
  const anchor = !follow && [...box.children].find(el => el.id && el.getBoundingClientRect().bottom > top);
  const before = anchor && anchor.getBoundingClientRect().top;
  morph(box, next);
  if (follow) bottom();
  else {
    if (anchor?.isConnected) box.scrollTop += anchor.getBoundingClientRect().top - before;
    track();
  }
  document.dispatchEvent(new CustomEvent("patched"));
}

// Coalesce bursts of run events without letting an older snapshot win.
let refreshing = false, dirty = false, jump = false;
async function update(force = false) {
  dirty = true;
  jump ||= force;
  if (refreshing) return;
  refreshing = true;
  try {
    while (dirty) {
      dirty = false;
      const forceNow = jump;
      jump = false;
      const fresh = await fetchParts(`/codex/${thread()}`, "talk");
      const next = fresh.querySelector("#part-talk");
      if (next) patch(next, forceNow);
    }
  } finally {
    refreshing = false;
  }
}

const input = form?.elements.text;

// Blurring the composer restores the phone navigation. Keep the tapped
// control in place until the click, and the keyboard up for follow-ups.
talk.addEventListener("pointerdown", event => {
  if (input && document.activeElement === input && event.button === 0 &&
      event.target.closest("#say button, .latest")) event.preventDefault();
});
function fitInput() {
  if (!input) return;
  const follow = following;
  input.style.height = "auto";
  input.style.height = input.scrollHeight + "px";
  if (follow) bottom();
}
function viewport() {
  const mobile = matchMedia("(max-width: 719px)").matches;
  const follow = following;
  const height = window.visualViewport?.height || window.innerHeight;
  document.body.classList.toggle("typing", mobile && document.activeElement === input);
  if (mobile && (window.visualViewport?.scale ?? 1) === 1)
    document.body.style.setProperty("--chat-height", Math.round(height) + "px");
  else document.body.style.removeProperty("--chat-height");
  fitInput();
  if (follow) bottom();
}
input?.addEventListener("input", fitInput);
input?.addEventListener("focus", viewport);
input?.addEventListener("blur", viewport);
window.visualViewport?.addEventListener("resize", viewport);
window.addEventListener("resize", viewport);
viewport();

if (form) $(".primary", form).disabled = false;
form?.addEventListener("submit", async event => {
  event.preventDefault();
  const text = form.elements.text.value.trim(), button = $(".primary", form);
  if (!text || button.disabled) return;
  button.disabled = true;
  button.setAttribute("aria-busy", "true");
  try {
    const sent = await api("POST", "/chat", { text, ...(thread() && { thread_id: thread() }) });
    if (input.value.trim() === text) input.value = "";
    fitInput();
    if (!thread()) {
      talk.dataset.thread = sent.thread_id;
      $(".chat-menu").hidden = false;
      $("[data-drop-thread]").hidden = false;
      history.replaceState({}, "", `/codex/${sent.thread_id}`);
    }
    update(true).catch(report);
  } catch (error) { report(error); }
  button.disabled = false;
  button.removeAttribute("aria-busy");
});

form?.elements.text.addEventListener("keydown", event => {
  if (event.key === "Enter" && !event.shiftKey && !event.isComposing && matchMedia("(pointer: fine)").matches) { event.preventDefault(); form.requestSubmit(); }
});

document.addEventListener("click", async event => {
  const button = event.target.closest("[data-decide]");
  if (button) {
    button.setAttribute("aria-busy", "true");
    const [message, index] = button.closest("[data-action]").dataset.action.split("/");
    await api("POST", `/chat/messages/${message}/actions/${index}`, { decision: button.dataset.decide }).catch(report);
    return update();
  }
  if (thread() && event.target.closest("[data-drop-thread]")) {
    $(".chat-menu").open = false;
    if (!await sure(t("Delete this chat? Its issues stay."))) return;
    await api("DELETE", `/chat/${thread()}`).then(() => location.href = "/codex").catch(report);
  }
});

onEvent(event => event.kind === "chat" && (event.thread !== thread() || update().catch(report), true));
setInterval(() => $("[data-state=waiting]") && update().catch(report), 6000);
bottom();

// Chat with Codex: plain text in, issues out.
import { $, api, refresh, report, sure, t } from "/js/core.js";
import { onEvent } from "/js/live.js";

const talk = $(".talk"), form = $("#say");
const thread = () => talk.dataset.thread;

const update = () => refresh("talk", thread() ? `/codex/${thread()}` : location.href).then(bottom).catch(() => {});

function bottom() {
  $("#part-talk").lastElementChild?.scrollIntoView({ block: "end", behavior: "smooth" });
}

form?.addEventListener("submit", async event => {
  event.preventDefault();
  const text = form.elements.text.value.trim(), button = $(".primary", form);
  if (!text) return;
  button.setAttribute("aria-busy", "true");
  try {
    const sent = await api("POST", "/chat", { text, ...(thread() && { thread_id: thread() }) });
    form.reset();
    form.elements.text.value = "";
    if (!thread()) {
      talk.dataset.thread = sent.thread_id;
      history.replaceState({}, "", `/codex/${sent.thread_id}`);
    }
    await update();
  } catch (error) { report(error); }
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
  if (event.target.closest("[data-drop-thread]") && await sure(t("Delete this chat? Its issues stay."))) {
    await api("DELETE", `/chat/${thread()}`).then(() => location.href = "/codex").catch(report);
  }
});

onEvent(event => event.kind === "chat" && (event.thread !== thread() || update(), true));
setInterval(() => $("[data-state=waiting]") && update(), 6000);
bottom();

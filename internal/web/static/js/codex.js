// Sign-in of the instance at OpenAI by a short code.
import { $, api, copy, refresh, reload, report, t, toast } from "/js/core.js";

let login = null, timer;

function show(on) {
  const box = $("[data-codex-login]");
  if (!box) return;
  $("[data-login-start]", box).hidden = on;
  $("[data-login-code]", box).hidden = !on;
}

async function poll() {
  if (!login) return;
  const state = await api("GET", `/admin/codex/login/${login}`).catch(() => null);
  if (state?.state === "done") {
    login = null;
    toast(t("Codex is connected"));
    return reload();
  }
  if (state && state.state !== "waiting") {
    login = null;
    show(false);
    return toast(state.error || t("The sign-in did not finish, try again"));
  }
  timer = setTimeout(poll, 2500);
}

const actions = {
  "login-go": async () => {
    const start = await api("POST", "/admin/codex/login");
    login = start.id;
    $("[data-code]").textContent = start.code;
    $("[data-login-url]").href = start.url;
    show(true);
    clearTimeout(timer);
    timer = setTimeout(poll, 2500);
  },
  "login-stop": async () => {
    clearTimeout(timer);
    await api("DELETE", `/admin/codex/login/${login}`);
    login = null;
    show(false);
  },
  "copy-code": () => copy($("[data-code]").textContent),
  "codex-test": async () => {
    toast(t("Codex works on a short task"));
    const r = await api("POST", "/admin/codex/test");
    $("[data-test-result]").textContent = t("It answered in %s s with %s, %s tokens", r.seconds, r.model || "Codex", r.tokens);
  },
};

document.addEventListener("click", async event => {
  for (const [name, run] of Object.entries(actions)) {
    const button = event.target.closest(`[data-${name}]`);
    if (!button) continue;
    button.setAttribute("aria-busy", "true");
    await run().catch(report);
    button.removeAttribute("aria-busy");
  }
});

// Keep a partially edited date range intact during the live queue refresh.
document.addEventListener("input", event => {
  const picker = event.target.closest(".usage-dates");
  if (!picker) return;
  picker.dataset.busy = "";
  if (event.target.name !== "from") return;
  const end = event.target.form.elements.to;
  end.min = event.target.value;
  if (end.value < end.min) end.value = end.min;
});

setInterval(() => login || document.hidden || refresh("state").catch(() => {}), 15000);

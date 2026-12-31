// Browser notifications, token permissions, invitations and one-time links.
import { $, $$, api, report, t } from "/js/core.js";

const bytes = text => Uint8Array.from(atob(text.replace(/-/g, "+").replace(/_/g, "/")), c => c.charCodeAt(0));

async function push() {
  const box = $("[data-push-box]"), key = document.body.dataset.push;
  if (!box || !key || !("PushManager" in window)) return;
  box.hidden = false;
  const worker = await navigator.serviceWorker.register("/sw.js");
  const show = async () => {
    const sub = await worker.pushManager.getSubscription();
    $("[data-push-on]", box).hidden = Boolean(sub);
    $("[data-push-off]", box).hidden = !sub;
    if (sub) $("[data-push-state]", box).textContent = t("On in this browser.");
    else if (Notification.permission === "denied") $("[data-push-state]", box).textContent = t("Blocked in the browser settings of this site.");
    return sub;
  };
  $("[data-push-on]", box).addEventListener("click", async () => {
    try {
      if (await Notification.requestPermission() !== "granted") return void show();
      const ready = await navigator.serviceWorker.ready;
      const sub = await ready.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: bytes(key) });
      // Browsers also send expirationTime. The API accepts only the endpoint and keys.
      const { endpoint, keys } = sub.toJSON();
      try {
        await api("POST", "/me/push", { endpoint, keys });
      } catch (error) {
        await sub.unsubscribe().catch(() => {});
        throw error;
      }
    } catch (error) { report(error); }
    show();
  });
  $("[data-push-off]", box).addEventListener("click", async () => {
    const sub = await show();
    if (sub) {
      await api("DELETE", "/me/push", { endpoint: sub.endpoint }).catch(report);
      await sub.unsubscribe();
    }
    show();
  });
  show();
}

// tokens shows one table for every project or one table per chosen project.
function tokens() {
  const form = $("form[data-token]");
  if (!form) return;
  const each = $("[data-per-project]", form);
  const update = () => {
    const all = form.elements["all_projects:b"].value === "1", chosen = $$('[name="projects:l"]:checked', form).map(n => n.value);
    if (all) each.checked = false;
    each.disabled = all;
    for (const box of $$("[data-perms]", form)) {
      const on = box.dataset.perms ? each.checked && chosen.includes(box.dataset.perms) : !each.checked;
      box.hidden = box.disabled = !on;
    }
  };
  form.addEventListener("change", update);
  update();
}

async function invitation() {
  const box = $("[data-page-secret=invite]"), secret = location.hash.slice(1);
  if (!box) return;
  history.replaceState({}, "", location.pathname);
  try {
    const view = await api("POST", "/invitations/accept", { secret, preview: true });
    const key = $("[data-invite-key]", box);
    key.textContent = view.project;
    key.hidden = false;
    $("[data-invite-title]", box).textContent = t("Join %s", view.name);
    $("[data-invite-text]", box).textContent = t("%s invites you.", view.invited_by);
    $("[data-invite-actions]", box).hidden = false;
    $("[data-invite-join]", box).addEventListener("click", () => api("POST", "/invitations/accept", { secret }).then(() => location.href = `/p/${view.project}`).catch(report));
  } catch (error) {
    $("[data-invite-title]", box).textContent = error.message;
  }
}

const field = $("[data-secret-field]");
if (field) {
  field.value = location.hash.slice(1);
  history.replaceState({}, "", location.pathname);
}
push().catch(() => {});
tokens();
invitation();

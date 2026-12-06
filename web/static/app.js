// Small progressive enhancements; every page works without this file.
document.documentElement.classList.add("js");
document.addEventListener("click", async (e) => {
  const btn = e.target.closest("[data-copy]");
  if (!btn) return;
  const original = btn.textContent;
  try {
    await navigator.clipboard.writeText(btn.dataset.copy);
    btn.textContent = "Link copied";
  } catch {
    window.prompt("Copy this link:", btn.dataset.copy);
  }
  setTimeout(() => (btn.textContent = original), 2000);
});

document.addEventListener("submit", (e) => {
  const msg = e.target.dataset.confirm;
  if (msg && !window.confirm(msg)) e.preventDefault();
});

// Review queue: "select all" and a count on the batch button.
document.addEventListener("change", (e) => {
  const boxes = document.querySelectorAll('input[form="batch"]');
  if (e.target.matches("[data-check-all]")) boxes.forEach((b) => (b.checked = e.target.checked));
  if (!e.target.matches('[data-check-all], input[form="batch"]')) return;
  const n = [...boxes].filter((b) => b.checked).length;
  const btn = document.querySelector("[data-selected-label]");
  if (btn) btn.textContent = n ? `${btn.dataset.selectedLabel} (${n})` : btn.dataset.selectedLabel;
});

// Teams message switches: the per-type switches only count while the main switch is on.
// On the contestant's page each change saves right away.
function syncNotify(box) {
  const on = box.querySelector("[data-notify-main]").checked;
  const group = box.querySelector(".switch-group");
  group.disabled = !on;
  group.classList.toggle("off", !on);
}
document.querySelectorAll("[data-notify]").forEach(syncNotify);
document.addEventListener("change", async (e) => {
  const box = e.target.closest("[data-notify]");
  if (!box) return;
  syncNotify(box);
  const form = e.target.closest("form[data-autosave]");
  if (!form) return;
  const status = form.querySelector("[data-status]");
  const show = (text, failed) => {
    status.textContent = text;
    status.classList.toggle("err", !!failed);
  };
  show("Saving…");
  try {
    const res = await fetch(form.action, { method: "POST", body: new FormData(form), credentials: "same-origin" });
    if (res.ok && !res.url.includes("err=")) show("Saved ✓");
    else show("Couldn't save. Please try again.", true);
  } catch {
    show("Couldn't save. Please try again.", true);
  }
});

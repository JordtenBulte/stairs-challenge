// Small progressive enhancements; every page works without this file.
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

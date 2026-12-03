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

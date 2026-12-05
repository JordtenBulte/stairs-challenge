// Climb form for contestants: pick the start and end photo (or a video), read when they were
// taken, warn about a swapped order or a long gap (never blocking), upload the files straight
// to storage, then submit the form.
(() => {
  const form = document.getElementById("climb-form");
  if (!form) return;

  const maxGap = Number(form.dataset.maxGap) * 60 * 1000;
  const maxBytes = Number(form.dataset.maxBytes);
  // All times are shown and entered in the challenge's time zone, whatever the phone is set to.
  const tz = form.dataset.tz || undefined;
  const statusEl = form.querySelector(".status");
  const submitBtn = form.querySelector('button[type="submit"]');
  const swapBtn = form.querySelector("[data-swap]");
  const notices = form.querySelector(".notices");
  const when = form.elements.climbed_at;
  const whenHint = form.querySelector("[data-when-hint]");
  const editing = /\/me\/climbs\/[^/]+$/.test(form.getAttribute("action"));
  let whenTouched = editing; // don't move the time of an existing climb on its own
  let busy = false;

  // ------------------------------------------------------------ slots

  const slots = {};
  for (const el of form.querySelectorAll(".slot")) {
    const s = {
      el,
      role: el.dataset.role,
      file: null,
      path: el.dataset.path || "",
      url: el.dataset.url || "",
      type: el.dataset.type || "",
      taken: el.dataset.taken || "",
      source: el.dataset.source || "",
    };
    s.hint = el.querySelector(".pick-hint").textContent;
    slots[s.role] = s;
    el.querySelector('input[type="file"]').addEventListener("change", (e) => {
      pick(s, e.target.files[0]);
      e.target.value = ""; // allow picking the same file again after a swap
    });
    render(s);
  }

  const mode = () => (form.elements.mode.value === "video" ? "video" : "photos");

  function showPanels() {
    for (const p of form.querySelectorAll("[data-panel]")) p.hidden = p.dataset.panel !== mode();
  }
  for (const r of form.querySelectorAll('input[name="mode"]')) {
    r.addEventListener("change", () => {
      showPanels();
      fillWhen();
    });
  }
  showPanels();
  check();

  async function pick(s, file) {
    if (!file) return;
    if (file.size > maxBytes) {
      setStatus(`That file is ${Math.round(file.size / 1e6)} MB; the limit is ${Math.round(maxBytes / 1e6)} MB. Keep videos short, about 30 seconds.`, true);
      return;
    }
    setStatus("");
    if (s.file && s.url) URL.revokeObjectURL(s.url);
    s.file = file;
    s.path = "";
    s.url = URL.createObjectURL(file);
    s.type = file.type || typeFromName(file.name);
    const meta = s.role === "video" ? await videoDate(file) : await photoDate(file);
    if (meta) {
      s.taken = meta;
      s.source = "photo";
    } else if (file.lastModified) {
      s.taken = new Date(file.lastModified).toISOString();
      s.source = "file";
    } else {
      s.taken = s.source = "";
    }
    render(s);
    check();
    fillWhen();
  }

  function render(s) {
    const img = s.el.querySelector("img");
    const vid = s.el.querySelector("video");
    const isVideo = s.type.startsWith("video/");
    img.hidden = !s.url || isVideo;
    vid.hidden = !s.url || !isVideo;
    if (s.url && isVideo && vid.src !== s.url) vid.src = s.url;
    if (s.url && !isVideo && img.src !== s.url) img.src = s.url;
    s.el.classList.toggle("has-file", Boolean(s.url));
    s.el.querySelector(".pick-hint").textContent = s.url ? "Change" : s.hint;
    let text = "";
    if (s.taken) {
      text = (s.source === "photo" ? "Taken " : "File date ") + formatDate(toDate(s.taken));
      if (s.source !== "photo") text += " — no recording date found in the file";
    } else if (s.url) {
      text = "No date found in this file";
    }
    s.el.querySelector(".slot-meta").textContent = text;
  }

  // ------------------------------------------------------------ checks (warnings only)

  function check() {
    notices.replaceChildren();
    const a = slots.start, b = slots.end;
    if (!a || !b) return;
    swapBtn.hidden = !(a.url && b.url);
    if (!a.taken || !b.taken) return;
    const gap = toDate(b.taken) - toDate(a.taken);
    if (gap < 0) {
      notice("Your end photo was taken before your start photo. Did you mix them up?", "Swap photos");
    }
    if (Math.abs(gap) > maxGap) {
      const mins = Math.round(Math.abs(gap) / 60000);
      notice(`Your photos were taken ${formatMinutes(mins)} apart. That's fine if it's right — it's checked during review.`);
    }
  }

  function notice(text, action) {
    const p = document.createElement("p");
    p.className = "notice";
    p.textContent = text + " ";
    if (action) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn small";
      btn.textContent = action;
      btn.addEventListener("click", swap);
      p.append(btn);
    }
    notices.append(p);
  }

  function swap() {
    const a = slots.start, b = slots.end;
    for (const k of ["file", "path", "url", "type", "taken", "source"]) [a[k], b[k]] = [b[k], a[k]];
    render(a);
    render(b);
    check();
    fillWhen();
  }
  swapBtn.addEventListener("click", swap);

  // The climb's time follows the start photo (or video) until the contestant sets it by hand.
  when.addEventListener("input", () => {
    whenTouched = true;
    whenHint.hidden = true;
  });
  function fillWhen() {
    if (whenTouched) return;
    const s = mode() === "video" ? slots.video : slots.start;
    if (!s || !s.taken) return;
    const d = toDate(s.taken);
    if (isNaN(d) || d > Date.now() + 5 * 60000) return;
    when.value = toInputValue(d);
    whenHint.textContent = mode() === "video" ? "Taken from your video." : "Taken from your start photo.";
    whenHint.hidden = false;
  }

  // ------------------------------------------------------------ submit

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (busy) return;
    const roles = mode() === "video" ? ["video"] : ["start", "end"];
    if (roles.some((r) => !slots[r].url)) {
      setStatus(mode() === "video" ? "Add a video of your climb." : "Add a photo at the start floor and one at the end floor.", true);
      return;
    }
    if (Number(form.elements.from.value) >= Number(form.elements.to.value)) {
      setStatus("The end floor must be above the start floor — only climbing up counts.", true);
      return;
    }
    busy = true;
    submitBtn.disabled = true;
    try {
      for (const r of roles) {
        const s = slots[r];
        if (!s.path) {
          setStatus(`Uploading ${r === "video" ? "video" : r + " photo"}…`);
          s.path = await upload(s);
        }
        form.elements[`${r}_path`].value = s.path;
        form.elements[`${r}_taken_at`].value = s.taken;
        form.elements[`${r}_taken_source`].value = s.source;
      }
      setStatus("Saving…");
      HTMLFormElement.prototype.submit.call(form);
    } catch (err) {
      setStatus(err.message || "Something went wrong. Please try again.", true);
      busy = false;
      submitBtn.disabled = false;
    }
  });

  async function upload(s) {
    let body = s.file;
    let type = s.type;
    if (s.role !== "video") {
      const small = await shrink(s.file);
      if (small) {
        body = small;
        type = "image/jpeg";
      }
    }
    const res = await fetch("/me/uploads", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ role: s.role, contentType: type, size: body.size }),
    });
    if (res.status === 401) throw new Error("Your login expired. Open your personal link again.");
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || "Upload failed. Please try again.");

    const fd = new FormData();
    fd.append("cacheControl", "3600");
    fd.append("", new Blob([body], { type }), "proof");
    const up = await fetch(data.uploadUrl, { method: "PUT", headers: { "x-upsert": "false" }, body: fd });
    if (!up.ok) throw new Error("Upload failed. Check your connection and try again.");
    return data.path;
  }

  // Photos are scaled down on the phone: enough to read a floor number, small to upload.
  async function shrink(file) {
    const src = URL.createObjectURL(file);
    try {
      const img = new Image();
      img.src = src;
      await img.decode();
      const scale = Math.min(1, 1920 / Math.max(img.naturalWidth, img.naturalHeight));
      const canvas = document.createElement("canvas");
      canvas.width = Math.round(img.naturalWidth * scale);
      canvas.height = Math.round(img.naturalHeight * scale);
      canvas.getContext("2d").drawImage(img, 0, 0, canvas.width, canvas.height);
      return await new Promise((resolve) => canvas.toBlob(resolve, "image/jpeg", 0.82));
    } catch {
      return null; // e.g. HEIC in a browser that can't show it: upload the original
    } finally {
      URL.revokeObjectURL(src);
    }
  }

  // ------------------------------------------------------------ file dates

  // photoDate reads the original "date taken" from the photo's EXIF data, as local time
  // ("2026-12-04T09:02:11", plus the zone when the phone recorded it).
  async function photoDate(file) {
    let view;
    try {
      view = new DataView(await file.slice(0, 512 * 1024).arrayBuffer());
    } catch {
      return null;
    }
    for (let i = 0; i + 14 < view.byteLength; i++) {
      // "Exif\0\0", followed by a TIFF header (JPEG APP1, and HEIC's Exif item)
      if (view.getUint32(i) === 0x45786966 && view.getUint16(i + 4) === 0) {
        try {
          const d = readTiffDate(view, i + 6);
          if (d) return d;
        } catch {
          /* keep looking */
        }
      }
    }
    return null;
  }

  function readTiffDate(v, t) {
    const order = v.getUint16(t);
    if (order !== 0x4949 && order !== 0x4d4d) return null;
    const le = order === 0x4949;
    const u16 = (o) => v.getUint16(t + o, le);
    const u32 = (o) => v.getUint32(t + o, le);
    if (u16(2) !== 42) return null;
    const entries = (ifd) => {
      const out = {};
      const n = u16(ifd);
      for (let k = 0; k < n; k++) out[u16(ifd + 2 + k * 12)] = ifd + 2 + k * 12;
      return out;
    };
    const text = (e) => {
      const count = u32(e + 4);
      const off = count > 4 ? u32(e + 8) : e + 8;
      let s = "";
      for (let k = 0; k < count; k++) {
        const c = v.getUint8(t + off + k);
        if (!c) break;
        s += String.fromCharCode(c);
      }
      return s;
    };
    const ifd0 = entries(u32(4));
    let date = "", zone = "";
    if (ifd0[0x8769]) {
      const exif = entries(u32(ifd0[0x8769] + 8));
      if (exif[0x9003]) date = text(exif[0x9003]); // DateTimeOriginal
      if (exif[0x9011]) zone = text(exif[0x9011]); // OffsetTimeOriginal
      if (!date && exif[0x9004]) date = text(exif[0x9004]); // DateTimeDigitized
    }
    if (!date && ifd0[0x0132]) date = text(ifd0[0x0132]); // DateTime
    const m = /^(\d{4}):(\d{2}):(\d{2}) (\d{2}):(\d{2}):(\d{2})/.exec(date);
    if (!m || m[1] === "0000") return null;
    let iso = `${m[1]}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${m[6]}`;
    if (/^[+-]\d{2}:\d{2}$/.test(zone)) iso += zone;
    return iso;
  }

  // videoDate reads the recording time from an MP4/MOV file's movie header (mvhd), in UTC.
  async function videoDate(file) {
    try {
      let pos = 0;
      while (pos + 8 <= file.size) {
        const h = new DataView(await file.slice(pos, pos + 16).arrayBuffer());
        let size = h.getUint32(0);
        let header = 8;
        if (size === 1) {
          size = Number(h.getBigUint64(8));
          header = 16;
        } else if (size === 0) {
          size = file.size - pos;
        }
        if (size < header) return null;
        if (boxType(h, 4) === "moov") {
          const moov = new DataView(await file.slice(pos + header, pos + Math.min(size, 8 << 20)).arrayBuffer());
          for (let p = 0; p + 8 <= moov.byteLength; ) {
            const s = moov.getUint32(p);
            if (boxType(moov, p + 4) === "mvhd") {
              const secs = moov.getUint8(p + 8) === 1 ? Number(moov.getBigUint64(p + 12)) : moov.getUint32(p + 12);
              const ms = (secs - 2082844800) * 1000; // seconds since 1904
              return secs && ms > Date.UTC(2000, 0, 1) ? new Date(ms).toISOString() : null;
            }
            if (s < 8) break;
            p += s;
          }
          return null;
        }
        pos += size;
      }
    } catch {
      /* not an MP4/MOV we can read */
    }
    return null;
  }

  const boxType = (v, o) => String.fromCharCode(v.getUint8(o), v.getUint8(o + 1), v.getUint8(o + 2), v.getUint8(o + 3));

  // ------------------------------------------------------------ helpers

  function typeFromName(name) {
    const ext = (name.split(".").pop() || "").toLowerCase();
    return { jpg: "image/jpeg", jpeg: "image/jpeg", png: "image/png", webp: "image/webp", heic: "image/heic",
      heif: "image/heif", mp4: "video/mp4", mov: "video/quicktime", webm: "video/webm" }[ext] || "";
  }

  function setStatus(text, isError) {
    statusEl.textContent = text;
    statusEl.classList.toggle("err", Boolean(isError));
  }

  function formatDate(d) {
    return d.toLocaleString(undefined, { timeZone: tz, weekday: "short", day: "numeric", month: "short",
      hour: "2-digit", minute: "2-digit", second: "2-digit" });
  }

  // Wall-clock parts of an instant in the challenge's time zone.
  function zoneParts(d) {
    const p = {};
    for (const { type, value } of new Intl.DateTimeFormat("en-US", { timeZone: tz, hourCycle: "h23",
      year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }).formatToParts(d)) {
      p[type] = Number(value);
    }
    return p;
  }

  // toDate reads a stored time. Photo metadata often has no zone: that is local wall-clock
  // time in the challenge's zone, not the phone's.
  function toDate(s) {
    if (/(Z|[+-]\d{2}:\d{2})$/.test(s)) return new Date(s);
    const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})/.exec(s);
    if (!m) return new Date(NaN);
    const asUTC = Date.UTC(+m[1], m[2] - 1, +m[3], +m[4], +m[5], +m[6]);
    const p = zoneParts(new Date(asUTC));
    const offset = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - asUTC;
    return new Date(asUTC - offset);
  }

  function formatMinutes(m) {
    if (m < 90) return `${m} minutes`;
    const h = Math.round(m / 6) / 10;
    return h < 48 ? `${h} hours` : `${Math.round(h / 24)} days`;
  }

  const pad = (n) => String(n).padStart(2, "0");
  function toInputValue(d) {
    const p = zoneParts(d);
    return `${p.year}-${pad(p.month)}-${pad(p.day)}T${pad(p.hour)}:${pad(p.minute)}`;
  }
})();

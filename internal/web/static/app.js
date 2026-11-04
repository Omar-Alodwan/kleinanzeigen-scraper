"use strict";

document.addEventListener("click", (e) => {
  const msg = e.target.dataset && e.target.dataset.confirm;
  if (msg && !confirm(msg)) e.preventDefault();
});

const form = document.getElementById("search-form");
if (form) initForm(form);

// Tabs and Run now/Pause/Resume stay on the same page, so they replace it in history instead of adding steps to Back.
for (const a of document.querySelectorAll(".tabs a")) {
  a.addEventListener("click", (e) => { e.preventDefault(); location.replace(a.href); });
}
for (const f of document.querySelectorAll("form.row-actions")) {
  f.addEventListener("submit", async (e) => {
    e.preventDefault();
    const btn = e.submitter;
    if (btn) btn.disabled = true;
    // "manual" stops fetch from following the redirect, which would render the whole page once for nothing.
    let ok = false;
    try {
      const r = await fetch(btn ? btn.formAction : f.action, { method: "POST", body: new FormData(f), redirect: "manual" });
      ok = r.ok || r.type === "opaqueredirect";
    } catch {}
    if (!ok) alert("That didn't work. The search may have been deleted, or the server is unreachable.");
    location.reload();
  });
}

const runs = document.querySelectorAll("[data-run]");
if (runs.length) watchRuns(runs);

// watchRuns shows a bar under each search that is queued or running, and reloads once one finishes.
function watchRuns(boxes) {
  let active = new Set();
  let lastRun = null;
  async function poll() {
    let st = {};
    try {
      const r = await fetch("/api/status");
      if (!r.ok) throw new Error(r.status);
      st = await r.json();
      // Any run finished since the page loaded, even one too quick to catch running: show its new numbers.
      const done = r.headers.get("X-Last-Run");
      if (lastRun !== null && done !== lastRun) { location.reload(); return; }
      lastRun = done;
    } catch { setTimeout(poll, 10000); return; }
    const now = new Set();
    let running = false;
    for (const box of boxes) {
      const s = st[box.dataset.run];
      box.hidden = !s;
      if (!s) continue;
      now.add(box.dataset.run);
      running = running || s.State === "running";
      box.classList.toggle("queued", s.State === "queued");
      box.querySelector(".run-bar span").style.width = s.State === "running" ? `${Math.round((100 * s.Done) / s.Total)}%` : "";
      box.querySelector("small").textContent = s.State === "running" ? `${s.Label} · step ${s.Done + 1} of ${s.Total}` : s.Label;
    }
    if ([...active].some((id) => !now.has(id))) { location.reload(); return; }
    active = now;
    // Fast only while something runs: a queued search can wait hours (night pause, backoff).
    setTimeout(poll, running ? 1500 : now.size ? 5000 : 15000);
  }
  poll();
}

function debounce(fn, ms) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

async function getJSON(url, options) {
  const r = await fetch(url, options);
  if (!r.ok) throw new Error(r.status);
  return r.json();
}

function el(tag, props, ...kids) {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids);
  return n;
}

function initForm(form) {
  const $ = (id) => document.getElementById(id);
  const saved = JSON.parse(form.dataset.attrs || "{}");
  let latest = 0; // ignores slow responses for an older keyword
  let latestCount = 0;

  const source = () => form.dataset.source;
  const updateCount = debounce(async () => {
    const box = $("count");
    if ($("keyword").value.trim().length < 2) { box.textContent = "–"; return; }
    if (source() !== "md" && $("location").value.trim() && !$("location_id").value) { box.textContent = "–"; return; }
    const mine = ++latestCount;
    try {
      const body = new URLSearchParams(new FormData(form));
      body.set("source", source());
      const t = await getJSON("/api/count", { method: "POST", body });
      // mydealz returns at most one page of 50 deals, so a full page means "more".
      const fmt = { ka: (n) => n.toLocaleString("en-US"), md: (n) => (n >= 50 ? "50+" : String(n)) };
      const keys = Object.keys(fmt).filter((k) => k in t);
      if (mine !== latestCount) return;
      box.classList.toggle("two", keys.length > 1);
      box.replaceChildren(...keys.map((k) => keys.length > 1
        ? el("div", {}, fmt[k](t[k]), el("small", { textContent: k === "ka" ? "Kleinanzeigen" : "mydealz" }))
        : fmt[k](t[k])));
    } catch {
      if (mine === latestCount) box.textContent = "–";
    }
  }, 300);

  function updateSummary() {
    const keyword = $("keyword").value.trim();
    $("p-site").textContent = { ka: "Kleinanzeigen", md: "mydealz", both: "Kleinanzeigen + mydealz" }[source()];
    $("p-category").textContent = $("category_name").value || "All categories";
    const place = $("location").value.trim();
    const radius = form.querySelector('[name="distance"]:checked');
    const km = radius ? Number(radius.value) : 0;
    $("p-where").textContent = place ? place + (km ? ` +${km} km` : "") : "All Germany";
    if (source() === "md") $("p-category").textContent = $("p-where").textContent = "–";
    const range = (min, max) => min && max ? `${min} to ${max} €` : max ? `up to ${max} €` : min ? `from ${min} €` : "Any price";
    const ka = range($("min_price").value, $("max_price").value), md = range($("md_min_price").value, $("md_max_price").value);
    $("p-price").textContent = { ka, md, both: `Kleinanzeigen ${ka.toLowerCase()} · mydealz ${md.toLowerCase()}` }[source()];
    $("p-title").textContent = keyword ? `${keyword} (ad title)` : "Ad title";
    const name = form.querySelector('[name="name"]');
    $("p-name").textContent = (name && name.value.trim()) || keyword || "Search name";
  }

  // The count costs an API call, so it never runs while the keyword is still being typed.
  function changed() {
    updateSummary();
    if (document.activeElement !== $("keyword")) updateCount();
  }

  function renderFilter(f, preset) {
    const chosen = (preset[f.name] || "").split(",");
    if (f.name.endsWith(".condition")) {
      const pills = el("div", { className: "pills" });
      for (const o of f.options) {
        const input = el("input", { type: "checkbox", name: "attr." + f.name, value: o.value, checked: chosen.includes(o.value) });
        pills.append(el("label", { className: "pill" }, input, el("span", { textContent: o.label })));
      }
      const legend = el("legend", { className: "field-label", textContent: f.label });
      return el("fieldset", { className: "plain wide" }, legend, pills);
    }
    const select = el("select", { name: "attr." + f.name }, el("option", { value: "", textContent: "Any" }));
    for (const o of f.options) select.append(el("option", { value: o.value, textContent: o.label }));
    select.value = chosen[0] || "";
    return el("label", {}, f.label, select);
  }

  async function loadFilters(category, preset) {
    const box = $("filters");
    box.replaceChildren();
    if (!category) { changed(); return; }
    let filters;
    try {
      filters = await getJSON("/api/filters?category=" + encodeURIComponent(category));
    } catch {
      box.append(el("p", { className: "field-error", textContent: "Couldn't load filters for this category." }));
      return;
    }
    if (category !== $("category_id").value) return;
    const shown = new Set();
    for (const f of filters) {
      shown.add(f.name);
      box.append(renderFilter(f, preset));
    }
    // Suggestions can include a sub-type the filter list doesn't show; keep it in the search.
    for (const [k, v] of Object.entries(preset)) {
      if (!shown.has(k)) box.append(el("input", { type: "hidden", name: "attr." + k, value: v }));
    }
    changed();
  }

  function choose(id, name, preset) {
    $("category_id").value = id;
    $("category_name").value = name;
    loadFilters(id, preset);
  }

  function option(label, sub, checked, onPick) {
    const input = el("input", { type: "radio", name: "category_choice", checked });
    input.addEventListener("change", onPick);
    return el("label", { className: "cat" }, input,
      el("span", {}, el("strong", { textContent: label }), el("small", { textContent: sub })));
  }

  const suggest = debounce(async (q) => {
    const box = $("categories");
    if (q.length < 2) return;
    const mine = ++latest;
    let list;
    try {
      list = await getJSON("/api/suggest?q=" + encodeURIComponent(q));
    } catch {
      if (mine !== latest) return;
      box.replaceChildren(el("p", { className: "field-error wide", textContent: "Couldn't load categories. You can still save for all categories." }));
      choose("", "", {});
      return;
    }
    if (mine !== latest) return;
    box.replaceChildren();
    list.slice(0, 5).forEach((s, i) => {
      box.append(option(s.name, s.parent, i === 0, () => choose(s.categoryId, s.name, s.attrs || {})));
    });
    box.append(option("All categories", "Every kind of ad", list.length === 0, () => choose("", "", {})));
    if (list.length) choose(list[0].categoryId, list[0].name, list[0].attrs || {});
    else choose("", "", {});
  }, 450);

  $("keyword").addEventListener("input", (e) => {
    updateSummary();
    suggest(e.target.value.trim());
  });

  const locList = $("location-list");
  let latestLoc = 0;
  const findLocation = debounce(async (q) => {
    const mine = ++latestLoc;
    if (q.length < 2) { locList.hidden = true; return; }
    let list;
    try { list = await getJSON("/api/locations?q=" + encodeURIComponent(q)); } catch { return; }
    if (mine !== latestLoc) return;
    locList.replaceChildren();
    for (const l of list.slice(0, 8)) {
      const b = el("button", { type: "button", textContent: l.region && l.region !== l.name ? `${l.name}, ${l.region}` : l.name });
      b.addEventListener("click", () => {
        $("location").value = l.name;
        $("location_id").value = l.id;
        $("location").setCustomValidity("");
        locList.hidden = true;
        changed();
      });
      locList.append(el("li", {}, b));
    }
    locList.hidden = list.length === 0;
  }, 350);

  $("location").addEventListener("input", (e) => {
    $("location_id").value = ""; // typed text only counts once a place is picked
    e.target.setCustomValidity("");
    findLocation(e.target.value.trim());
  });
  for (const r of form.querySelectorAll('[name="source"]')) {
    r.addEventListener("input", () => {
      form.dataset.source = r.value; // runs before the form's own input/change handlers
      $("location").setCustomValidity(""); // a hidden field must not block saving; submit checks again
    });
  }
  form.addEventListener("submit", (e) => {
    if (source() !== "md" && $("location").value.trim() && !$("location_id").value) {
      e.preventDefault();
      $("location").setCustomValidity("Pick a place from the list, or clear this field.");
      $("location").reportValidity();
    }
  });
  // "input" fires on every key and only refreshes the summary; "change" fires once a field is finished.
  form.addEventListener("input", updateSummary);
  form.addEventListener("change", updateCount);
  $("keyword").addEventListener("change", updateCount); // it sits outside the form element

  updateSummary();
  if ($("category_id").value) loadFilters($("category_id").value, saved);
  else if ($("keyword").value.trim()) updateCount();
}

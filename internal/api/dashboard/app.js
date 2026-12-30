// The dashboard. It only uses the public API, and puts names and labels on the
// page as text, never as HTML.

const DAY = 86400000;
const REFRESH = 30000;
const PAGE = 10;
const byId = (id) => document.getElementById(id);

let project = sessionStorage.getItem("project");
let key = sessionStorage.getItem("key");
let shown = ""; // the data on screen, to leave the page alone while nothing changes
let reviewSize = PAGE;
let latestLoad = 0;

// ---------- Helpers ----------

function el(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  return fill(node, attributes, children);
}

function svg(tag, attributes = {}, ...children) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  return fill(node, attributes, children);
}

function fill(node, attributes, children) {
  for (const [name, value] of Object.entries(attributes)) {
    if (value === undefined || value === false) continue;
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else node.setAttribute(name, value);
  }
  node.append(...children);
  return node;
}

// Names and labels come in any language, so each sets its own direction.
const word = (text, tag = "bdi", attributes = {}) => el(tag, { dir: "auto", ...attributes }, text);
const percent = (x) => (x === null ? "n/a" : `${Math.round(x * 100)}%`);
const score = (x) => (x === null ? "n/a" : x.toFixed(2));
const count = (x) => x.toLocaleString("en");
const plural = (n, one, many = `${one}s`) => `${count(n)} ${n === 1 ? one : many}`;
const day = (t) => new Date(t).toLocaleDateString("en", { month: "short", day: "numeric", timeZone: "UTC" });

function table(headers, rows) {
  return el("table", {},
    el("thead", {}, el("tr", {}, ...headers.map((h) => el("th", { scope: "col" }, h)))),
    el("tbody", {}, ...rows.map((cells) => el("tr", {}, ...cells.map((c) => el("td", {}, c))))));
}

const tip = byId("tip");
function showTip(text, x, y) {
  tip.textContent = text;
  tip.hidden = false;
  const box = tip.getBoundingClientRect();
  tip.style.left = `${Math.min(Math.max(8, x - box.width / 2), innerWidth - box.width - 8)}px`;
  tip.style.top = `${y - box.height - 12 < 8 ? y + 20 : y - box.height - 12}px`;
}
const hideTip = () => { tip.hidden = true; };

// ---------- Data ----------

async function get(path, parameters = {}) {
  const query = new URLSearchParams(parameters);
  const response = await fetch(`v1/projects/${encodeURIComponent(project)}/${path}?${query}`, {
    headers: { Authorization: `Bearer ${key}` },
  });
  const body = await response.json();
  if (!response.ok) throw Object.assign(new Error(body.error.message), { status: response.status });
  return body;
}

function moment() {
  const chosen = byId("as-of").value;
  return chosen ? { as_of: `${chosen}T23:59:59Z` } : {};
}

async function load() {
  const turn = ++latestLoad;
  const at = moment();
  try {
    const [report, drift, history] = await Promise.all([
      get("report", at), get("drift", at), get("history", { ...at, bucket: "day" }),
    ]);
    if (turn !== latestLoad) return; // a newer choice is on its way
    byId("stale").textContent = "";
    const { as_of: end, ...rest } = drift;
    const data = JSON.stringify([report, rest, history, at]);
    if (data !== shown) {
      shown = data;
      render(report, drift, history, new Date(end));
    }
  } catch (error) {
    if (turn !== latestLoad) return;
    if (error.status === 401 || error.status === 404) {
      close();
      byId("open-error").textContent = "This project and key do not go together. Check both and try again.";
    } else {
      byId("stale").textContent = "The server is not answering. Trying again shortly.";
      if (!shown) byId("headline").textContent = "No connection";
    }
  }
}

// ---------- The page ----------

function render(report, drift, history, end) {
  hideTip();
  renderLead(report, drift);
  renderAnnotators(drift, history, end);
  renderReview(report);
  renderConfusions(report.confusions);
  renderPairs(report);
}

function reading(alpha) {
  if (alpha === null) return "There is not enough variety in the labels to score them yet.";
  if (alpha >= 0.8) return "Overall, the labels are reliable.";
  if (alpha >= 0.667) return "Overall, the labels support tentative conclusions only.";
  return "Overall, agreement is too low to rely on the labels.";
}

function list(names) {
  return new Intl.ListFormat("en").formatToParts(names)
    .map((part) => (part.type === "element" ? word(part.value) : part.value));
}

function renderLead(report, drift) {
  const drifting = drift.annotators.filter((a) => a.status === "drifting");
  const steady = drift.annotators.filter((a) => a.status === "steady");
  const headline = byId("headline");
  if (report.labels === 0) {
    headline.textContent = "No labels yet";
  } else if (drifting.length === 1) {
    const [a] = drifting;
    headline.replaceChildren(word(a.annotator),
      ` agreed with the others ${percent(a.baseline.agreement)} of the time. In the last ${drift.window_days} days it was ${percent(a.recent.agreement)}.`);
  } else if (drifting.length > 1) {
    headline.replaceChildren(...list(drifting.map((a) => a.annotator)), " agree with the others less than before.");
  } else if (steady.length > 0) {
    headline.textContent = "Everyone is as steady as before";
  } else {
    headline.textContent = "Too early to tell if anyone is drifting";
  }
  byId("subline").textContent = report.labels === 0
    ? "Send the first ones to this project and they show up here."
    : reading(report.alpha) + (drifting.length ? " Look at the items before you judge: an unclear guideline looks the same." : "");

  const stat = (name, value) => el("div", {}, el("dt", {}, name), el("dd", {}, value));
  byId("stats").replaceChildren(
    el("div", { class: "alpha" }, el("dt", {}, "Krippendorff's alpha"), el("dd", {}, score(report.alpha)), scale(report.alpha)),
    stat("Items", count(report.items)),
    stat("Labels", count(report.labels)),
    stat("To review", count(report.flagged.length)));
}

// scale shows where alpha falls between chance and full agreement.
function scale(alpha) {
  const width = 400;
  const mark = (at, name) => [
    svg("line", { class: "limit", x1: at * width, x2: at * width, y1: 0, y2: 16 }),
    svg("text", { x: at * width, y: 32, "text-anchor": "middle" }, name),
  ];
  return svg("svg", { viewBox: `0 0 ${width} 36`, role: "img", "aria-label": `Alpha is ${score(alpha)}. From 0.67 it is tentative, and from 0.8 reliable.` },
    svg("rect", { class: "track", y: 4, width, height: 8, rx: 4 }),
    svg("rect", { class: "value", y: 4, width: Math.max(0, alpha ?? 0) * width, height: 8, rx: 4 }),
    svg("text", { y: 32 }, "0 chance"),
    ...mark(0.667, "0.67 tentative"), ...mark(0.8, ""),
    svg("text", { x: 0.8 * width + 14, y: 32 }, "0.8 reliable"));
}

const STATUS = { drifting: "▼ Drifting", steady: "✓ Steady", not_enough_data: "Not enough data" };

function renderAnnotators(drift, history, end) {
  const points = new Map(history.by_annotator.map((a) => [a.annotator, a.points]));
  const from = end - (drift.window_days + drift.baseline_days) * DAY;
  const someoneDrifts = drift.annotators.some((a) => a.status === "drifting");

  byId("annotators").replaceChildren(...drift.annotators.map((a) => {
    const known = a.baseline.agreement !== null && a.recent.agreement !== null;
    return el("article", { class: `person ${a.status}` },
      el("header", {}, word(a.annotator, "h3"), el("span", { class: "status" }, STATUS[a.status])),
      el("p", { class: "change" }, ...(known
        ? [el("b", {}, percent(a.baseline.agreement)), " before, ", el("b", {}, percent(a.recent.agreement)), " in the last 7 days"]
        : ["Few shared items in one of the periods"])),
      trend(a, points.get(a.annotator) ?? [], from, end, drift.window_days));
  }));
  byId("annotators-table").replaceChildren(
    table(["Annotator", "Status", "Before", "Items", "Last 7 days", "Items"], drift.annotators.map((a) => [
      word(a.annotator), STATUS[a.status], percent(a.baseline.agreement), count(a.baseline.items),
      percent(a.recent.agreement), count(a.recent.items),
    ])),
    ...(someoneDrifts ? [el("p", { class: "hint" }, "For everyone who is not drifting, the averages leave out the drifting annotators. The daily lines include them.")] : []));
}

function trend(annotator, all, from, end, windowDays) {
  const width = 320, height = 130, left = 34, right = 10, top = 8, bottom = 22;
  const x = (t) => left + ((t - from) / (end - from)) * (width - left - right);
  const y = (share) => top + (1 - share) * (height - top - bottom);
  // A day's score is drawn at noon, or at the end of a day that is not over.
  const points = all.map((p) => ({ ...p, t: Math.min(Date.parse(p.start) + DAY / 2, +end) })).filter((p) => p.t >= from);
  const recentFrom = end - windowDays * DAY;

  const cursor = svg("line", { class: "cursor", y1: top, y2: height - bottom, visibility: "hidden" });
  const dot = svg("circle", { class: "dot", r: 5, visibility: "hidden" });
  const chart = svg("svg", { viewBox: `0 0 ${width} ${height}`, role: "img", "aria-label": `Daily agreement of ${annotator.annotator}, from ${day(from)} to ${day(end)}. The numbers are in the table below.` },
    svg("rect", { class: "recent", x: x(recentFrom), y: top, width: x(+end) - x(recentFrom), height: height - top - bottom }),
    ...[0, 0.5, 1].flatMap((share) => [
      svg("line", { class: "grid", x1: left, x2: width - right, y1: y(share), y2: y(share) }),
      svg("text", { x: left - 6, y: y(share) + 4, "text-anchor": "end" }, percent(share)),
    ]),
    svg("text", { x: left, y: height - 6 }, day(from)),
    svg("text", { x: width - right, y: height - 6, "text-anchor": "end" }, day(end)),
    svg("polyline", { class: "trend", points: points.map((p) => `${x(p.t)},${y(p.agreement)}`).join(" ") }),
    cursor, dot);

  const last = points.at(-1);
  const rest = () => {
    hideTip();
    cursor.setAttribute("visibility", "hidden");
    if (last) place(last);
  };
  const place = (p) => {
    dot.setAttribute("cx", x(p.t));
    dot.setAttribute("cy", y(p.agreement));
    dot.setAttribute("visibility", "visible");
  };
  rest();
  chart.addEventListener("pointermove", (event) => {
    if (!last) return;
    const box = chart.getBoundingClientRect();
    const zoom = box.width / width;
    const at = (event.clientX - box.left) / zoom;
    const p = points.reduce((a, b) => (Math.abs(x(b.t) - at) < Math.abs(x(a.t) - at) ? b : a));
    place(p);
    cursor.setAttribute("x1", x(p.t));
    cursor.setAttribute("x2", x(p.t));
    cursor.setAttribute("visibility", "visible");
    showTip(`${day(p.start)}: ${percent(p.agreement)}\n${plural(p.items, "shared item")}`, box.left + x(p.t) * zoom, box.top + y(p.agreement) * zoom);
  });
  chart.addEventListener("pointerleave", rest);
  return chart;
}

function renderReview(report) {
  const items = report.flagged.slice(0, reviewSize);
  byId("review-note").textContent = report.flagged.length
    ? `${plural(report.flagged.length, "item")} below ${percent(report.threshold)} agreement, the most disputed first. Choose one to see its history.`
    : "No item falls below the threshold.";
  byId("review").replaceChildren(...(items.length ? [table(["Item", "Agreement", "Labels"], items.map((r) => [
    el("button", { onclick: () => openItem(r.item) }, word(r.item)),
    percent(r.agreement),
    el("div", { class: "given" }, ...Object.entries(r.labels).map(([person, label]) =>
      el("span", { class: r.majority !== null && label !== r.majority && "odd" }, word(person, "i"), " ", word(label)))),
  ]))] : []));
  const more = byId("more");
  more.hidden = report.flagged.length <= reviewSize;
  more.onclick = () => { reviewSize += 20; renderReview(report); };
}

function renderConfusions(confusions) {
  if (!confusions.length) {
    byId("confusions").textContent = "Nothing has been mixed up.";
    return;
  }
  const top = confusions.slice(0, 8);
  const most = top[0].count;
  byId("confusions").replaceChildren(el("div", { class: "bars" }, ...top.flatMap((c) => [
    el("span", {}, word(c.labels[0]), " / ", word(c.labels[1])),
    el("span", { class: "track" },
      svg("svg", { viewBox: "0 0 100 16", preserveAspectRatio: "none", "aria-hidden": "true" },
        svg("rect", { class: "value", width: (c.count / most) * 100, height: 16 })),
      el("b", {}, count(c.count))),
  ])));
}

function renderPairs(report) {
  const people = report.by_annotator.map((a) => a.annotator).sort();
  if (people.length < 2) {
    byId("pairs").textContent = "This needs at least two annotators.";
    return;
  }
  const limit = 12;
  if (people.length > limit) {
    const lowest = report.pairs.filter((p) => p.kappa !== null).sort((a, b) => a.kappa - b.kappa).slice(0, limit);
    byId("pairs").replaceChildren(table(["The lowest pairs", "Kappa", "Shared items"], lowest.map((p) => [
      el("span", {}, word(p.first), " and ", word(p.second)), score(p.kappa), count(p.shared),
    ])));
    return;
  }
  const pairs = new Map(report.pairs.flatMap((p) => [[JSON.stringify([p.first, p.second]), p], [JSON.stringify([p.second, p.first]), p]]));
  const step = (kappa) => (kappa === null ? "" : kappa < 0.4 ? "k1" : kappa < 0.6 ? "k2" : kappa < 0.8 ? "k3" : "k4");
  byId("pairs").replaceChildren(el("table", { class: "matrix" },
    el("thead", {}, el("tr", {}, el("td", { class: "self" }), ...people.map((p) => word(p, "th", { scope: "col" })))),
    el("tbody", {}, ...people.map((a) => el("tr", {}, word(a, "th", { scope: "row" }), ...people.map((b) => {
      if (a === b) return el("td", { class: "self" });
      const p = pairs.get(JSON.stringify([a, b]));
      return el("td", {
        class: step(p.kappa),
        onpointerenter: (event) => {
          const box = event.target.getBoundingClientRect();
          showTip(`${a} and ${b}\n${plural(p.shared, "shared item")}`, box.left + box.width / 2, box.top);
        },
        onpointerleave: hideTip,
      }, score(p.kappa));
    }))))));
}

async function openItem(name) {
  let item;
  try {
    item = await get(`items/${encodeURIComponent(name)}`);
  } catch (error) {
    byId("stale").textContent = `The history could not be read: ${error.message}.`;
    return;
  }
  const newest = new Map(item.history.map((e, i) => [e.annotator, i]));
  byId("item-name").replaceChildren(word(name));
  byId("item-history").replaceChildren(...item.history.map((e, i) => {
    const counts = newest.get(e.annotator) === i && e.label !== null;
    return el("li", { class: counts && "counts" },
      word(e.annotator, "b"), ...(e.label === null ? [" withdrew the label"] : [" said ", word(e.label)]),
      ...(counts || e.label === null ? [] : [" (no longer counts)"]),
      el("time", { datetime: e.labeled_at }, new Date(e.labeled_at).toLocaleString("en", { dateStyle: "medium", timeStyle: "short" })));
  }));
  byId("item").showModal();
}

// ---------- Opening and closing ----------

function open() {
  byId("welcome").hidden = true;
  byId("project").hidden = false;
  byId("name").textContent = project;
  byId("headline").textContent = "Loading…";
  byId("sample").hidden = project !== "sample-data";
  document.title = `${project} · Annotation agreement`;
  load();
}

function close() {
  latestLoad++;
  sessionStorage.clear();
  project = key = null;
  shown = "";
  reviewSize = PAGE;
  byId("as-of").value = "";
  byId("project").hidden = true;
  byId("welcome").hidden = false;
  document.title = "Annotation agreement";
}

byId("open").addEventListener("submit", (event) => {
  event.preventDefault();
  const form = new FormData(event.target);
  project = form.get("project").trim();
  key = form.get("key").trim();
  sessionStorage.setItem("project", project);
  sessionStorage.setItem("key", key);
  byId("open-error").textContent = "";
  event.target.reset();
  open();
});
byId("close").addEventListener("click", close);
byId("as-of").addEventListener("change", load);
byId("now").addEventListener("click", () => { byId("as-of").value = ""; load(); });

setInterval(() => { if (project && !document.hidden) load(); }, REFRESH);

if (project && key) open();
else byId("welcome").hidden = false;

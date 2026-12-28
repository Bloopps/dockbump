// Page de suivi des mises à jour de dockbump. Lecture seule.
//
// Tout le texte est composé par l'outil (Go) et lu dans /etat.json ; le navigateur ne calcule que ce qui dépend de l'heure
// (décomptes, « depuis … », heure locale, frise). Le DOM est construit avec createElement et du texte : rien de ce que
// l'instantané contient n'est interprété comme du HTML.
//
// ?theme=dark|light · ?ouvert=app1,app2 (ou tout)
"use strict";
(() => {
const NB = "\u00a0", MIN = 60e3, H = 60 * MIN, D = 24 * H;
const SCHEMA = 4, REFRESH = 60e3, RETRY = 5e3, WAIT = 10e3, TICK = 10e3, SEEN = "dockbump-vu2";
const Q = new URLSearchParams(location.search), root = document.documentElement;
if (["dark", "light"].includes(Q.get("theme"))) root.classList.add(Q.get("theme"));

// ── outils ─────────────────────────────────────────────────────────────────
const SVG = "http://www.w3.org/2000/svg";
const ICONS = {
  shield: ["M12 3l7.500 2.800v5.400c0 4.800-3.200 8-7.500 9.800-4.300-1.800-7.500-5-7.500-9.800V5.800z", "M12 8.500v4", "M12 15.800v.01"],
  up: ["M12 19V5", "M6 11l6-6 6 6"], check: ["M5 12.500l4.500 4.500L19 7.500"], x: ["M6.500 6.500l11 11", "M17.500 6.500l-11 11"], pause: ["M9 6.500v11", "M15 6.500v11"], minus: ["M6.500 12h11"],
  warn: ["M12 4.500l8.500 14.500H3.500z", "M12 10.500v3.500", "M12 16.500v.01"], clock: ["M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16z", "M12 8v4.300l2.800 1.700"],
  eye: ["M3 12s3.500-6 9-6 9 6 9 6-3.500 6-9 6-9-6-9-6z", "M12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4z", "M4.500 4.500l15 15"],
  power: ["M12 4v8", "M7.200 7.200a6.800 6.800 0 1 0 9.600 0"], copy: ["M9 9h11v11H9z", "M5 15V5h10"], out: ["M9 6h9v9", "M18 6L6.500 17.500"], chev: ["M6 9.500l6 6 6-6"],
};
function svg(tag, attrs) { const e = document.createElementNS(SVG, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e; }
function icon(name, cls) {
  const s = svg("svg", { class: "ic" + (cls ? " " + cls : ""), viewBox: "0 0 24 24", "aria-hidden": "true" });
  for (const d of ICONS[name] || []) s.append(svg("path", { d }));
  return s;
}
function el(tag, cls, ...kids) {
  const e = document.createElement(tag); if (cls) e.className = cls;
  for (const k of kids.flat()) if (k != null && k !== false && k !== "") e.append(k);
  return e;
}
function btn(cls, ...kids) { const b = el("button", cls, ...kids); b.type = "button"; return b; }
const plural = (n, one, many) => `${n}${NB}${n > 1 ? many || one + "s" : one}`;
// espaces insécables : devant « : », dans les guillemets, entre un nombre et son mot
const tidy = t => String(t).replace(/ (?=[:;?!»])/g, NB).replace(/« /g, "«" + NB).replace(/(\d) (?=[a-zà-ÿ])/g, "$1" + NB);
// identifiants stables d'un dessin à l'autre : ce qui était ouvert le reste
let scope = "", uid = 0;
const nextId = () => `${scope}-${++uid}`;

// ── heures : le navigateur ne calcule que cela ─────────────────────────────
let skew = 0;                                         // écart avec l'horloge du serveur
const now = () => Date.now() + skew;
const two = n => String(n).padStart(2, "0");
const hm = t => { const d = new Date(t); return two(d.getHours()) + ":" + two(d.getMinutes()); };
const days = (t, n) => { const a = new Date(t), b = new Date(n); a.setHours(12, 0, 0, 0); b.setHours(12, 0, 0, 0); return Math.round((a - b) / D); };
const wday = t => new Date(t).toLocaleDateString("fr-FR", { weekday: "short", day: "numeric" }).replace(" ", NB);
const dmy = t => new Date(t).toLocaleDateString("fr-FR", { day: "2-digit", month: "2-digit" });
function clock(t, n) {                                // « à 14:07 », « demain à 02:00 », « jeu. 24 à 02:00 »
  const k = days(t, n), h = "à" + NB + hm(t);
  return k === 0 ? h : k === 1 ? "demain " + h : k === -1 ? "hier " + h : (Math.abs(k) < 7 ? wday(t) : "le " + dmy(t)) + " " + h;
}
function stamp(t, n) { const k = days(t, n); return (k === 0 ? "" : k === -1 ? "hier " : k > -6 ? wday(t) + ", " : dmy(t) + ", ") + hm(t); }
function dur(ms) {                                    // « 12 min », « 4 h 10 », « 1 j 4 h »
  const m = Math.max(1, Math.round(ms / MIN)), h = Math.floor(m / 60), j = Math.floor(h / 24);
  if (m < 60) return m + NB + "min";
  if (h < 24) return h + NB + "h" + (m % 60 ? NB + two(m % 60) : "");
  return j + NB + "j" + (h % 24 ? NB + (h % 24) + NB + "h" : "");
}
function age(ms) { const m = Math.max(1, Math.floor(ms / MIN)); return m < 60 ? m + NB + "min" : m < 1440 ? Math.floor(m / 60) + NB + "h" : Math.floor(m / 1440) + NB + "j"; }
const fresh = (ms, t, n) => ms < MIN ? "Vérifié à l'instant" : ms < H ? "Vérifié il y a " + age(ms) : "Vérifié " + clock(t, n);
const LIVE = { in: (t, n) => t > n ? "dans " + dur(t - n) : "à la prochaine vérification", since: (t, n) => age(n - t), clock, fresh: (t, n) => fresh(n - t, t, n), stale: (t, n) => dur(n - t) };
function live(kind, sec) {
  const t = sec * 1000, s = el("span", kind === "fresh" ? "" : "nw", LIVE[kind](t, now()));
  s.dataset.live = kind; s.dataset.t = t; return s;
}
function tick() {
  const n = now();
  document.querySelectorAll("[data-live]").forEach(e => { const t = LIVE[e.dataset.live](+e.dataset.t, n); if (e.textContent !== t) e.textContent = t; });
  document.querySelectorAll("[data-until]").forEach(e => { e.hidden = +e.dataset.until <= n; });
}

// ── morceaux de texte ──────────────────────────────────────────────────────
function parts(list) {
  const soon = (list.find(p => p.k === "in") || {}).at;
  return list.map(p => {
    switch (p.k) {
      case "tag": return el("span", "tag", p.t);
      case "link": return anchor(p.t, p.url);
      case "red": case "amber": case "green": return el("span", "c-" + p.k, tidy(p.t));
      case "br": return el("br");
      case "in": case "since": return live(p.k, p.at);
      case "clock": return soon ? until(live(p.k, p.at), p.at) : live(p.k, p.at);
      default: return soon && p.t === ", " ? until(el("span", "", p.t), soon) : tidy(p.t);
    }
  });
}
// l'heure d'une installation n'a plus de sens une fois passée : « au prochain passage » suffit
function until(e, sec) { e.dataset.until = sec * 1000; e.hidden = sec * 1000 <= now(); return e; }
function sayLine(list, cls) {
  const soon = (list.flat().find(p => p.k === "in") || {}).at;
  return el("span", cls || "say", list.map(f => { const s = el("span", "", parts(f)); return soon && f.every(p => p.k === "clock") ? until(s, soon) : s; }));
}
// un lien ne sort que vers https, dans un nouvel onglet, sans rien dire d'où il vient
function anchor(t, u) {
  if (!String(u || "").startsWith("https://")) return el("span", "", t);
  const a = el("a", "", el("span", "", t), icon("out")); a.href = u; a.target = "_blank"; a.rel = "noopener noreferrer"; return a;
}
const chip = t => t ? [el("span", "tag", t), " "] : null;
function version(a) {
  if (a.img) return el("span", "ver", "nouvelle image");
  if (a.to) return el("span", "ver", el("span", "nw", (a.from || "?") + " →"), " ", el("b", "nw", a.to));
  return a.cur ? el("span", "ver", chip(a.tag), a.cur) : null;
}

// ── composants ─────────────────────────────────────────────────────────────
const KIND = { fail: ["Problèmes", "x", "échec"], issue: ["Problèmes", "warn", "issue signalée"], grave: ["Sécurité", "shield", "faille grave"], sec: ["Sécurité", "shield", "faille"],
  new: ["Nouvelles versions", "up", "nouvelle version"], auto: ["Nouvelles versions", "clock", "installation prévue"], part: ["Suivi incomplet", "eye", "suivi incomplet"],
  hold: ["Suivi incomplet", "pause", "en pause"], ok: ["À jour", "check", "à jour"] };
const GROUPS = ["Problèmes", "Sécurité", "Nouvelles versions", "Suivi incomplet", "À jour"];
const SEV = { critical: ["critique", "critiques"], high: ["grave", "graves"], medium: ["moyenne", "moyennes"], low: ["faible", "faibles"], unknown: ["non publiée", "non publiées"] };
const sev = s => SEV[s] ? s : "unknown";

function copyBtn(t, what) {
  const b = btn("", icon("copy", "i-copy"), icon("check", "i-ok")); b.id = nextId(); b.dataset.copy = t; b.setAttribute("aria-label", "Copier " + what); return b;
}
// un tag ou une version à changer : l'ancien, le nouveau (c'est lui qui se copie), puis la commande
function swap(w) {
  const old = el("span", "old", el("span", "sr", "de "), w.from), to = el("b", "", el("span", "sr", " à "), w.to), arrow = el("span", "arr", "→"); arrow.setAttribute("aria-hidden", "true");
  return el("div", "", el("div", "do", tidy(w.label)), el("div", "cmd", el("code", "chg", old, arrow, to), copyBtn(w.to, w.to)), w.cmd ? [el("div", "next", "puis"), copyBox(w.cmd)] : null);
}
function copyBox(c) {
  const b = copyBtn(c, "la commande");
  return el("div", "cmd", el("code", "", c.split(/( )/).map(w => w !== " " && w.length < 25 ? el("span", "nw", w) : w)), b);
}
function actBody(a) {
  const out = a.cmds.map(copyBox);
  if (a.then) out.push(el("div", "then", "puis ", a.then.flatMap((p, i) => i ? [el("i", "", "›"), " ", el("b", "nw", p), " "] : [el("b", "nw", p), " "])));
  return out;
}
function actions(list) {
  if (list.length === 1) return el("div", "", el("div", "do", tidy(list[0].label)), actBody(list[0]));
  const id = nextId(), tabs = el("div", "tabs"), box = el("div", "", tabs); tabs.setAttribute("role", "tablist");
  list.forEach((a, i) => {
    const t = btn("", tidy(a.label)), p = el("div", "", actBody(a));
    t.id = `${id}-${i}`; t.setAttribute("role", "tab"); t.setAttribute("aria-selected", String(!i)); t.setAttribute("aria-controls", `${id}-p${i}`); t.tabIndex = i ? -1 : 0;
    p.id = `${id}-p${i}`; p.setAttribute("role", "tabpanel"); p.setAttribute("aria-labelledby", t.id); p.hidden = i > 0;
    tabs.append(t); box.append(p);
  });
  return box;
}
function vulnPanel(v) {
  const box = el("div", "panel");
  for (const g of v.groups) {
    const items = g.items || [], cited = g.cited || [];
    if (g.version) box.append(el("div", "ph", (items.length + cited.length > 1 ? "Corrigées en " : "Corrigée en ") + g.version + (v.of ? " de " + v.of : ""), g.notes ? anchor("Notes", g.notes) : null));
    for (const i of items) {
      const title = el("div", "", i.title); title.lang = "en";
      box.append(el("div", "vr", el("span", "sev s-" + sev(i.sev), SEV[sev(i.sev)][0]), el("div", "", title, i.dep ? el("div", "dep", "dans la dépendance " + i.dep) : null,
        el("div", "ids", i.cve ? anchor(i.cve, i.cve_url) : null, i.ghsa ? anchor(i.ghsa, i.url) : null))));
    }
    if (cited.length) box.append(el("div", "vr", el("span", "sev s-unknown", SEV.unknown[cited.length > 1 ? 1 : 0]),
      el("div", "", cited.length > 1 ? "Citées dans les notes, détail pas encore publié" : "Citée dans les notes, détail pas encore publié", el("div", "ids", cited.map(i => el("span", "", i))))));
  }
  return box;
}
function issuePanel(list) {
  return el("div", "panel", list.map(i => {
    const title = el("div", "", i.title); title.lang = "en";
    return el("div", "vr", el("span", "sev s-issue", i.after ? "bug" : "ouverte"), el("div", "", title, el("div", "ids", anchor("#" + i.n, i.url), i.after ? el("span", "", "corrigé après " + i.after) : null)));
  }));
}
function facts(rows) {
  const dl = el("dl", "facts");
  for (const r of rows) {
    if (r.issues) { dl.append(el("dd", "wide", issuePanel(r.issues))); continue; }
    if (r.hist) { dl.append(el("dt", "", r.label), el("dd", "hist", r.hist.flatMap(h => [el("span", "", stamp(h.at * 1000, now())), el("span", "", tidy(h.text))]))); continue; }
    if (!r.vulns) { dl.append(el("dt", "", r.label), el("dd", "", parts(r.parts || []))); continue; }
    const by = {};
    for (const g of r.vulns.groups) { for (const i of g.items || []) by[sev(i.sev)] = (by[sev(i.sev)] || 0) + 1; if (g.cited) by.unknown = (by.unknown || 0) + g.cited.length; }
    const id = nextId(), sevs = Object.keys(SEV).filter(s => by[s]), chip = s => el("span", "sev s-" + s, by[s] + NB + SEV[s][by[s] > 1 ? 1 : 0]);
    const b = btn("chips", sevs.slice(0, -1).map(chip), el("span", "last", chip(sevs.at(-1)), icon("chev", "chev")));
    b.id = id + "-b"; b.setAttribute("aria-expanded", "false"); b.setAttribute("aria-controls", id); b.dataset.open = id;
    const p = el("dd", "wide", vulnPanel(r.vulns)); p.id = id; p.hidden = true;
    dl.append(el("dt", "", r.label), el("dd", "", b), p);
  }
  return dl;
}
function rest(list, plain) {
  return el("div", "rest", el("div", "rk", plain ? null : icon("check"), plain ? "Services" : "À jour"),
    list.flatMap(s => [el("span", "rn", s.name), el("span", "ver", chip(s.tag), s.ver ? el("span", "nw", s.ver) : null)]));
}
// un service ou un plugin parmi plusieurs : une ligne, et le détail au toucher ; seul, son détail est déjà ouvert
function item(i, alone, down, dl) {
  const say = down && i.halt || i.say, more = [i.swap ? swap(i.swap) : null, i.acts ? actions(i.acts) : null, dl(i.rows)].filter(Boolean), fold = !alone && more.length;
  const line = [icon(KIND[i.kind][1]), el("span", "head", el("span", "it-n", i.name), version(i)), say ? sayLine(say) : null, fold ? icon("chev", "chev") : null];
  const body = more.length ? el("div", "it-d", more) : null, li = (...kids) => el("li", "k-" + i.kind, kids);
  if (!fold) return li(el("div", "it", line), body);
  const s = el("summary", "it", line), d = el("details", "", s, body); d.id = `${scope}-i-${i.name}`; s.id = d.id + "-s"; return li(d);
}
function sheet(d, down) {
  const keep = rows => (rows || []).filter(r => !(down && r.plan)), dl = rows => { const l = keep(rows); return l.length ? facts(l) : null; };
  const top = [d.swap ? swap(d.swap) : null, d.acts ? actions(d.acts) : null].filter(Boolean);
  return el("div", d.items ? "detail multi" : "detail", d.items && top.length ? el("div", "top", top) : top,
    d.items ? el("ul", "items", d.items.map(i => item(i, d.items.length === 1, down, dl))) : null, dl(d.rows), d.rest ? rest(d.rest, d.plain) : null);
}
function row(a, down) {
  const [, ic, word] = KIND[a.kind], badge = el("span", "badge", icon(ic)), say = down && a.halt || a.say;
  if (isNew.has(a.name)) {
    const dot = el("span", "fresh"); dot.setAttribute("role", "img"); dot.setAttribute("aria-label", "nouveau depuis la dernière visite"); badge.append(el("span", "sr", word), dot);
  } else { badge.setAttribute("role", "img"); badge.setAttribute("aria-label", word); }
  const line = [badge, el("span", "head", el("span", "name", a.name), version(a)), say ? sayLine(say) : null], cls = "row" + (say ? "" : " solo");
  if (!a.sheet) return el("div", `app ${cls} k-${a.kind}`, line);
  scope = "app-" + a.name; uid = 0;
  const sum = el("summary", cls, line, icon("chev", "chev")), d = el("details", "app k-" + a.kind, sum, sheet(a.sheet, down)); d.id = scope; sum.id = scope + "-s"; d.dataset.app = a.name;
  return d;
}
function fold(list, alone, down) {
  const sum = el("summary", "row", el("span", "badge", icon("check")), el("span", "head", el("span", "name", alone ? plural(list.length, "application") : plural(list.length, "autre"))),
    el("span", "say names", list.flatMap((a, i) => [el("span", "nw", a.name + (i < list.length - 1 ? "," : "")), " "])), icon("chev", "chev"));
  const d = el("details", "fold k-ok", sum, list.map(a => row(a, down))); d.id = "a-jour"; sum.id = "a-jour-s"; return d;
}
function header(v, sub) {
  return el("header", "verdict t-" + v.tone, el("span", "v-ic", icon(v.icon)), el("div", "", el("h1", "", tidy(v.title)), v.parts ? el("p", "v-p", parts(v.parts)) : null, sub ? el("p", "v-t", sub) : null));
}
// ce que l'outil ne suit pas : une section comme les autres, sans rien à faire.
function unwatched(off) {
  if (!off) return null;
  const badge = () => el("span", "badge", icon("minus")), n = off.items.length;
  const list = off.items.map(i => el("div", "app row k-off", badge(), el("span", "head", el("span", "name", i.name)), el("span", "say", i.why)));
  let body = list;
  if (n > 1) {
    const sum = el("summary", "row", badge(), el("span", "head", el("span", "name", tidy(off.sum))),
      el("span", "say names", off.items.flatMap((i, k) => [el("span", "nw", i.name + (k < n - 1 ? "," : "")), " "])), icon("chev", "chev"));
    body = el("details", "fold k-off", sum, list); body.id = "off"; sum.id = "off-s";
  }
  return el("section", "", el("h2", "", "Non suivis", el("span", "n", String(n))), el("div", "card", body));
}
function foot(s) { return el("footer", "foot", el("p", "", (s.settings || []).map(x => el("span", "", tidy(x))))); }

// ── frise : les noms tant qu'ils tiennent, sinon des points empilés à toucher ──
let meter;
const zoom = () => parseFloat(getComputedStyle(document.documentElement).fontSize) / 16;     // 1 = taille normale du texte
function widthOf(t) { meter = meter || document.createElement("canvas").getContext("2d"); meter.font = `600 ${14 * zoom()}px ${getComputedStyle(document.body).fontFamily}`; return Math.ceil(meter.measureText(t).width) + 16; }
function plan(events, onCount) {
  const all = events.map(e => ({ ...e, at: e.at * 1000 })), box = el("div", "plan"), pick = el("div", "pick"), card = el("div", "card", box); pick.hidden = true;
  if (all.some(e => e.sec) && all.some(e => !e.sec)) card.append(el("div", "legend", el("span", "", el("i", "sec"), "correctif de sécurité"), el("span", "", el("i"), "nouvelle version")));
  card.append(pick);
  const draw = () => {
    const W = box.clientWidth, n = now(), Z = zoom(), LV = 28 * Z; if (!W) return;
    const list = all.filter(e => e.at > n); box.replaceChildren(); pick.hidden = true; onCount(list.length); if (!list.length) return;
    const last = list.at(-1).at - n, span = last > D ? Math.min(Math.ceil(last / (6 * H)) * 6 * H, 4 * D) : D, x = t => Math.min(1, (t - n) / span) * W, xe = e => Math.min(W - 6, Math.max(16, x(e.at)));
    // 1. les noms sur au plus 4 niveaux
    const levels = [], placed = [];
    for (const e of list) {
      const w = widthOf(e.name), left = Math.max(-12, Math.min(xe(e) - w / 2, W + 12 - w)); let l = 0;
      while (l < 4 && (levels[l] || []).some(([a, b]) => left < b + 4 && left + w > a - 4)) l++;
      if (l === 4) break;
      (levels[l] = levels[l] || []).push([left, left + w]); placed.push({ e, left, l });
    }
    const names = placed.length === list.length, put = (n, s) => { for (const k in s) n.style[k] = typeof s[k] === "number" ? s[k] + "px" : s[k]; box.append(n); return n; };
    // 2. à défaut, des colonnes de points
    const slotN = W < 480 ? 10 : 20, cols = new Map();
    if (!names) for (const e of list) { const i = Math.min(slotN - 1, Math.floor((e.at - n) / span * slotN)); cols.set(i, [...(cols.get(i) || []), e]); }
    const top = names ? levels.length * LV + 8 : Math.max(44, Math.min(5, Math.max(...[...cols.values()].map(c => c.length))) * 17 + 12);
    put(el("div", "axis"), { top });
    if (names) {
      for (const { e, l } of placed) if (l && !placed.some(o => !o.l && Math.abs(xe(o.e) - xe(e)) < 4)) put(el("i", "stem"), { left: xe(e), top: top - l * LV - 8, height: l * LV + 8 });
      for (const { e, left, l } of placed) { const b = btn("ev", e.name); b.dataset.go = e.app; b.setAttribute("aria-label", `${e.name}, ${clock(e.at, n)}`); put(b, { left, top: top - (l + 1) * LV - 8 }); }
      for (const { e } of placed) put(el("i", "pt" + (e.sec ? " sec" : "")), { left: xe(e), top });
    } else for (const [i, c] of cols) {
      const w = W / slotN, b = btn("slot"), max = c.length > 5 ? 4 : c.length; b.setAttribute("aria-expanded", "false"); b.setAttribute("aria-label", `${plural(c.length, "installation")}, ${clock(c[0].at, n)}`);
      for (let k = 0; k < max; k++) { const p = el("i", "pt" + (c[k].sec ? " sec" : "")); p.style.top = (top - 11 - k * 17) + "px"; b.append(p); }
      if (c.length > max) { const m = el("span", "plus", "+" + (c.length - max)); m.style.top = (top - 14 - max * 17) + "px"; b.append(m); }
      b.addEventListener("click", ev => { ev.stopPropagation(); const on = b.getAttribute("aria-expanded") === "true"; box.querySelectorAll(".slot").forEach(s => s.setAttribute("aria-expanded", "false")); if (on) { pick.hidden = true; return; }
        b.setAttribute("aria-expanded", "true"); pick.replaceChildren(el("p", "", plural(c.length, "installation")), ...c.map(e => { const g = btn("", el("i", "pt" + (e.sec ? " sec" : "")), el("span", "h", clock(e.at, now()).replace("à" + NB, "")), el("span", "m", e.name), version(e)); g.dataset.go = e.app; return g; })); pick.hidden = false; });
      put(b, { left: i * w, top: 0, width: w, height: top + 8 });
    }
    // 3. l'axe : maintenant, puis des heures rondes (ou des jours)
    put(el("i", "now"), { left: 0, top });
    const t = new Date(n), step = W < 480 ? 6 : 3;
    if (span > D) {                                          // plusieurs jours : une bande et un nom par jour
      for (let from = n; from < n + span;) {
        t.setHours(24, 0, 0, 0); const to = Math.min(+t, n + span), a = x(from), b = x(to), k = days(from, n);
        if (+t < n + span) box.prepend(put(el("i", "sep"), { left: b, top: 0, height: top + 14 + 16 * Z }));
        for (const txt of k === 0 ? ["aujourd'hui", "auj."] : k === 1 ? ["demain", "dem."] : [wday(from), String(new Date(from).getDate())]) { const lab = put(el("span", "tl", txt), { left: (a + b) / 2, top: top + 15 }); if (lab.offsetWidth <= b - a - 4) break; lab.remove(); }
        from = +t;
      }
    } else {
      const nowL = put(el("span", "tl first", "maintenant"), { left: -4, top: top + 15 }); let right = nowL.offsetWidth + 6;
      t.setMinutes(0, 0, 0); do t.setHours(t.getHours() + 1); while (t.getHours() % step);
      for (; +t - n <= span; t.setHours(t.getHours() + step)) {
        const px = x(+t); if (!names || !placed.some(({ e }) => Math.abs(xe(e) - px) < 12)) put(el("i", "tk"), { left: px, top: top - 3 });
        const lab = put(el("span", "tl", t.getHours() ? t.getHours() + NB + "h" : "minuit"), { left: px, top: top + 15 }), w = lab.offsetWidth / 2;
        if (px - w < right || px + w > W + 14) lab.remove(); else right = px + w + 8;
      }
    }
    box.style.height = (top + 16 + 18 * Z) + "px";
  };
  card.draw = draw; card.busy = () => !pick.hidden; return card;
}

// ── page ───────────────────────────────────────────────────────────────────
const app = document.getElementById("app"), says = document.getElementById("live"), fav = document.querySelector("link[rel=icon]");
let data = null, raw = "", drawPlan = null, planCard = null, offline = 0, isNew = new Set(), opened = (Q.get("ouvert") || Q.get("open") || "").split(",").filter(Boolean);
const FAV = { red: "#bd3028", sec: "#bd3028", amber: "#a86a0c", blue: "#1a55bf", green: "#1a7a43", grey: "#535d69" };
function tab(title, tone, ic) {
  document.title = title;
  fav.setAttribute("href", "data:image/svg+xml," + encodeURIComponent(`<svg xmlns="${SVG}" viewBox="0 0 32 32"><rect width="32" height="32" rx="9" fill="${FAV[tone] || FAV.grey}"/><g transform="translate(4 4)" fill="none" stroke="#fff" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round">${(ICONS[ic] || []).map(d => `<path d="${d}"/>`).join("")}</g></svg>`));
}
const screen = (s, act) => { tab(s.title, s.tone, s.icon); scope = "ecran"; uid = 0; return [header({ ...s, parts: s.text ? [{ k: "text", t: s.text }] : null }), act ? el("div", "urgent", actions([act])) : null]; };

function draw() {
  drawPlan = planCard = null;
  if (!data) return screen({ tone: "amber", icon: "warn", title: "Page déconnectée", text: "Nouvel essai dans quelques secondes." });
  if (data.screen) return screen(data.screen, data.screen.act);
  const s = data.snapshot, down = data.down, out = [], main = el("main");
  if (offline) {
    const b = el("div", "strip", icon("warn"), el("div", "", "Page déconnectée ", el("span", "", "· état reçu ", live("clock", data.now)))); b.setAttribute("role", "status"); out.push(b);
  }
  const v = down ? { count: 1, tone: "red", icon: "power", title: "dockbump ne tourne plus" } : s.verdict;
  tab((v.count ? `(${v.count}) ` : "") + "Mises à jour", v.tone, v.icon);
  const h = header(v, down ? null : live("fresh", s.end));
  if (down) { scope = "arret"; uid = 0; h.lastChild.append(el("p", "v-p", "Aucune vérification depuis ", live("stale", s.end))); out.push(h, el("div", "urgent", actions([down])), el("p", "known", "Dernier état connu, ", live("clock", s.end))); } else out.push(h);
  for (const g of GROUPS) {
    if (g === "Sécurité" && s.plan && !down) {
      const n = el("span", "n"), sec = el("section", "", el("h2", "", "Installations prévues", n));
      planCard = plan(s.plan, k => { n.textContent = k; sec.hidden = !k; }); sec.append(planCard); main.append(sec); drawPlan = planCard.draw;
    }
    const l = s.apps.filter(a => KIND[a.kind][0] === g); if (!l.length) continue;
    const quiet = l.filter(a => a.kind === "ok" && !a.say), loud = l.filter(a => !quiet.includes(a)), alone = l.length === s.apps.length;
    main.append(el("section", "", alone ? null : el("h2", "", g, el("span", "n", String(l.length))), el("div", "card", loud.map(a => row(a, down)), quiet.length ? fold(quiet, !loud.length, down) : null)));
  }
  const off = unwatched(s.off); if (off) main.append(off);
  out.push(main, foot(s));
  return out;
}

// Redessine sans rien fermer : lignes ouvertes, onglets, failles dépliées, focus et position de lecture sont gardés.
function render() {
  const open = [...document.querySelectorAll("details[open][id]")].map(d => d.id), shown = [...document.querySelectorAll("[data-open][aria-expanded=true]")].map(b => b.id);
  const tabs = [...document.querySelectorAll("[role=tab][aria-selected=true]")].map(t => [t.id, t.textContent]), focus = document.activeElement && document.activeElement.id;
  const mark = scrollY > 0 && [...document.querySelectorAll(".app[id], .fold[id]")].find(e => e.offsetParent && e.getBoundingClientRect().bottom > 0), top = mark && mark.getBoundingClientRect().top;
  app.replaceChildren(...draw().filter(Boolean));
  const get = id => document.getElementById(id);
  for (const id of open) { const d = get(id); if (d && d.tagName === "DETAILS") d.open = true; }
  for (const id of shown) { const b = get(id); if (b && b.dataset.open) toggle(b, true); }
  for (const [id, text] of tabs) { const t = get(id); if (t && t.textContent === text) select(t); }
  if (opened.length) {
    const all = opened.includes("tout");
    document.querySelectorAll(all ? "details" : "details.app").forEach(d => { if (all || opened.includes(d.dataset.app)) { d.open = true; const f = d.closest(".fold"); if (f) f.open = true; } });
    if (all) { document.querySelectorAll("[data-open]").forEach(b => toggle(b, true)); }
    opened = [];
  }
  if (drawPlan) drawPlan();
  const f = focus && get(focus); if (f) f.focus({ preventScroll: true });
  const again = mark && get(mark.id); if (again) scrollBy(0, again.getBoundingClientRect().top - top);
}

// « Nouveau » : ce que la visite précédente n'avait pas vu. La référence est lue une fois, à l'ouverture de la page.
let before;
function markNew() {
  const apps = data.snapshot ? data.snapshot.apps : [];
  try {
    if (before === undefined) before = JSON.parse(localStorage.getItem(SEEN) || "null");
    isNew = new Set(before ? apps.filter(a => a.say && before[a.name] !== a.sig).map(a => a.name) : []);
    if (apps.length) localStorage.setItem(SEEN, JSON.stringify(Object.fromEntries(apps.map(a => [a.name, a.sig]))));
  } catch (e) { /* navigateur sans stockage : pas de repère */ }
}

let timer = 0, loading = false;
async function load() {
  if (loading) return;
  loading = true; clearTimeout(timer);
  let wait = REFRESH;
  try {
    const r = await fetch("/etat.json", { cache: "no-store", signal: AbortSignal.timeout(WAIT) });
    if (!r.ok) throw new Error("HTTP " + r.status);
    const d = JSON.parse(await r.text());
    if (d.schema !== SCHEMA) { location.reload(); return; }  // l'outil a changé de version : cet onglet date d'avant
    skew = d.now * 1000 - Date.now();
    // l'heure du serveur change à chaque réponse : seul le reste décide d'un nouveau dessin
    const text = JSON.stringify([d.snapshot, d.screen, d.down]), back = offline > 1;
    offline = 0;
    if (d.screen) wait = RETRY;                              // rien à montrer encore : l'instantané peut arriver d'un instant à l'autre
    if (data) data.now = d.now;
    if (text !== raw) { raw = text; data = d; markNew(); render(); } else if (back) render(); else tick();
  } catch (e) {                                              // un essai manqué n'est rien ; deux de suite, la page le dit
    offline++; wait = RETRY;
    if (offline === 2 || (!data && offline === 1)) render(); else tick();
  } finally { loading = false; }
  timer = setTimeout(load, wait);
}

// ── gestes ─────────────────────────────────────────────────────────────────
function copy(b) {
  const done = () => { b.classList.add("ok"); says.textContent = "Copié"; clearTimeout(b._t); b._t = setTimeout(() => { b.classList.remove("ok"); says.textContent = ""; }, 1800); };
  // en http sur le réseau local, la page n'est pas un « contexte sécurisé » : l'API moderne manque, l'ancienne suffit
  const old = () => {
    const t = document.createElement("textarea"); t.value = b.dataset.copy; t.style.position = "fixed"; t.style.opacity = "0"; document.body.append(t); t.select();
    try { if (document.execCommand("copy")) done(); } catch (e) { /* rien copié : pas de coche */ }
    t.remove(); b.focus({ preventScroll: true });
  };
  if (navigator.clipboard && isSecureContext) navigator.clipboard.writeText(b.dataset.copy).then(done, old); else old();
}
function toggle(b, on) { b.setAttribute("aria-expanded", String(on)); document.getElementById(b.dataset.open).hidden = !on; }
function select(t) { for (const b of t.parentElement.children) { const on = b === t; b.setAttribute("aria-selected", String(on)); b.tabIndex = on ? 0 : -1; document.getElementById(b.getAttribute("aria-controls")).hidden = !on; } }
const motion = () => matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";
function go(name) {                                          // de la frise à la ligne de l'application
  const d = document.getElementById("app-" + name); closePick(); if (!d) return;
  d.open = true; d.classList.remove("flash"); void d.offsetWidth; d.classList.add("flash");
  d.scrollIntoView({ behavior: motion(), block: "start" }); d.querySelector("summary").focus({ preventScroll: true });
}
document.addEventListener("click", e => {
  const q = s => e.target.closest(s); let b;
  if (b = q("[data-copy]")) return copy(b);
  if (b = q("[role=tab]")) return select(b);
  if (b = q("[data-open]")) return toggle(b, b.getAttribute("aria-expanded") !== "true");
  if (b = q("[data-go]")) return go(b.dataset.go);
  if (b = q(".app[open] > summary")) { const d = b.parentElement; if (d.getBoundingClientRect().top < 0) requestAnimationFrame(() => d.scrollIntoView({ block: "start" })); return; }   // fermée d'en bas : on reste sur elle
  if (!q(".pick")) closePick();
});
app.addEventListener("click", () => {});                     // Safari sur iPhone : un toucher hors d'un bouton n'arrive à document que si un parent écoute
function closePick() { document.querySelectorAll(".pick").forEach(p => { p.hidden = true; }); document.querySelectorAll(".slot").forEach(s => s.setAttribute("aria-expanded", "false")); }
document.addEventListener("keydown", e => {
  if (e.key === "Escape") return closePick();
  const t = e.target.closest && e.target.closest("[role=tab]"), step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
  if (t && step) { const l = [...t.parentElement.children], n = l[(l.indexOf(t) + step + l.length) % l.length]; select(n); n.focus(); e.preventDefault(); }
});
let rz, minute = 0;
addEventListener("resize", () => { clearTimeout(rz); rz = setTimeout(() => drawPlan && drawPlan(), 80); });
document.addEventListener("visibilitychange", () => { if (!document.hidden) { tick(); load(); } });
setInterval(() => { tick(); if (drawPlan && ++minute % 6 === 0 && !planCard.busy() && !planCard.contains(document.activeElement)) drawPlan(); }, TICK);
load();
})();

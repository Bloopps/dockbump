// Page de suivi des mises à jour de dockbump. Lecture seule.
//
// Tout le texte est composé par l'outil (Go) et lu dans /etat.json ; le navigateur ne calcule que ce qui dépend de l'heure
// (décomptes, « depuis … », heure locale). Le DOM est construit avec createElement et du texte : rien de ce que
// l'instantané contient n'est interprété comme du HTML.
//
// ?theme=dark|light · ?ouvert=app1,app2 (ou tout)
"use strict";
(() => {
const NB = "\u00a0", MIN = 60e3, H = 60 * MIN, D = 24 * H;
const SCHEMA = 7, REFRESH = 60e3, RETRY = 5e3, WAIT = 10e3, TICK = 10e3, SEEN = "dockbump-vu2";
const Q = new URLSearchParams(location.search), root = document.documentElement;
if (["dark", "light"].includes(Q.get("theme"))) root.classList.add(Q.get("theme"));

// ── outils ─────────────────────────────────────────────────────────────────
const SVG = "http://www.w3.org/2000/svg";
const ICONS = {
  shield: ["M12 3l7.500 2.800v5.400c0 4.800-3.200 8-7.500 9.800-4.300-1.800-7.500-5-7.500-9.800V5.800z", "M12 8.500v4", "M12 15.800v.01"],
  up: ["M12 19V5", "M6 11l6-6 6 6"], check: ["M5 12.500l4.500 4.500L19 7.500"], x: ["M6.500 6.500l11 11", "M17.500 6.500l-11 11"], pause: ["M9 6.500v11", "M15 6.500v11"], minus: ["M6.500 12h11"],
  warn: ["M12 4.500l8.500 14.500H3.500z", "M12 10.500v3.500", "M12 16.500v.01"], clock: ["M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16z", "M12 8v4.300l2.800 1.700"],
  eye: ["M3 12s3.500-6 9-6 9 6 9 6-3.500 6-9 6-9-6-9-6z", "M12 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4z", "M4.500 4.500l15 15"],
  power: ["M12 4v8", "M7.200 7.200a6.800 6.800 0 1 0 9.600 0"], out: ["M9 6h9v9", "M18 6L6.500 17.500"], chev: ["M6 9.500l6 6 6-6"],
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
  if (planCard && !planCard.contains(document.activeElement)) planCard.draw();   // sauf si le clavier y est : il perdrait sa place
}

// ── morceaux de texte ──────────────────────────────────────────────────────
// une commande : un mot ne se coupe que s'il est plus long que la ligne ; un chemin, après « / » ou « = »
const command = t => el("code", "tag cmd", t.split(" ").flatMap((w, i) => [i ? " " : null,
  /[/=]/.test(w) ? el("span", "", w.split(/([/=])/).flatMap((x, k) => k % 2 ? [x, el("wbr")] : [x])) : el("span", "word", w)]));
function parts(list) {
  const soon = (list.find(p => p.k === "in") || {}).at;
  return list.map(p => {
    switch (p.k) {
      case "tag": return el("span", "tag", p.t);
      case "cmd": return command(p.t);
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
// un bouton qui ouvre la liste des failles d'une application, sur un de ses services et une de ses lignes
function opens(b, id, app, who, label) { b.id = id; b.dataset.flaws = app; b.dataset.who = who || ""; b.dataset.label = label || ""; b.setAttribute("aria-haspopup", "dialog"); return b; }
const hasFlaws = a => !!a.sheet && [a.sheet, ...(a.sheet.items || [])].some(x => (x.rows || []).some(r => r.vulns));
// « Corrige 5 failles graves dans redis » : les mots qui annoncent des failles ouvrent leur liste
function words(f, app, who) {
  const i = f.findIndex(p => p.flaws), n = f.filter(p => p.flaws).length;
  return i < 0 || !app ? parts(f) : [parts(f.slice(0, i)), opens(btn("words", parts(f.slice(i, i + n))), `f-${app}-${who || ""}`, app, who), parts(f.slice(i + n))].flat();
}
function sayLine(list, cls, app, who) {
  const soon = (list.flat().find(p => p.k === "in") || {}).at;
  return el("span", cls || "say", list.map(f => { const s = el("span", "", words(f, app, who)); return soon && f.every(p => p.k === "clock") ? until(s, soon) : s; }));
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
  ask: ["Suivi incomplet", "eye", "failles à confirmer"], hold: ["Suivi incomplet", "pause", "en pause"], ok: ["À jour", "check", "à jour"] };
const GROUPS = ["Problèmes", "Sécurité", "Nouvelles versions", "Suivi incomplet", "À jour"];
const SEV = { critical: ["critique", "critiques"], high: ["grave", "graves"], medium: ["moyenne", "moyennes"], low: ["faible", "faibles"], unknown: ["non publiée", "non publiées"] };
const sev = s => SEV[s] ? s : "unknown", ORDER = Object.keys(SEV);

// un titre de GitHub : ce qui est entre accents graves est du code
function title(t) {
  const d = el("div", "", String(t).split("`").map((s, i, all) => i % 2 ? (i < all.length - 1 ? el("code", "", s) : "`" + s) : s));
  d.lang = "en"; return d;
}
// une faille ou une issue : son titre, puis « gravité · où · référence »
const entry = (kind, head, word, ...refs) => el("li", "s-" + kind, head, el("div", "say", [el("b", "", word), ...refs].filter(Boolean).map(x => el("span", "", x))));
// ses deux numéros ouvrent chacun leur page : cve.org et GitHub
const num = (t, u) => { if (!t) return null; const a = anchor(t, u), s = a.querySelector("svg"); if (s) s.remove(); return a; };
const flaw = (i, fix) => entry(sev(i.sev), title(i.title), SEV[sev(i.sev)][0], i.dep ? "dans " + i.dep : null, fix, num(i.cve, i.cve_url), num(i.ghsa, i.url));
const cited = l => entry("unknown", el("div", "", (l.length > 1 ? "Citées" : "Citée") + " dans les notes, détail pas encore publié"), SEV.unknown[l.length > 1 ? 1 : 0], ...l);
const issue = i => entry("issue", title(i.title), i.after ? "bug" : "ouverte", i.after ? "corrigé après " + i.after : null, anchor("#" + i.n, i.url));
const size = g => (g.items || []).length + (g.cited || []).length, release = (v, g) => g.version + (v.of ? " de " + v.of : "");
// les plus graves d'abord, avec la version qui les corrige
const worst = v => v.groups.flatMap(g => (g.items || []).map(i => ({ i, fix: g.version ? "corrigée en " + release(v, g) : null })))
  .sort((a, b) => ORDER.indexOf(sev(a.i.sev)) - ORDER.indexOf(sev(b.i.sev)));
function facts(rows, app, who) {
  const dl = el("dl", "facts");
  for (const r of rows) {
    const answer = (cls, ...kids) => dl.append(el("dt", "", r.label), el("dd", cls, ...kids));
    if (r.issues) { answer("", el("ul", "list", r.issues.map(issue))); continue; }
    if (r.hist) { answer("hist", r.hist.flatMap(h => [el("span", "", stamp(h.at * 1000, now())), el("span", "", tidy(h.text))])); continue; }
    if (!r.vulns) { answer("", parts(r.parts || [])); continue; }
    const full = r.vulns.groups.filter(size), by = {}, add = (s, n) => { if (n) by[s] = (by[s] || 0) + n; };
    if (full.length === 1 && size(full[0]) === 1) {                     // une seule faille : elle se lit tout de suite
      const g = full[0], i = (g.items || [])[0]; answer("", el("ul", "list", i ? flaw(i, g.version ? "corrigée en " + release(r.vulns, g) : null) : cited(g.cited))); continue;
    }
    for (const g of full) { for (const i of g.items || []) add(sev(i.sev), 1); add("unknown", (g.cited || []).length); }
    const id = nextId(), sevs = ORDER.filter(s => by[s]), count = s => el("span", "s-" + s, by[s] + NB + SEV[s][by[s] > 1 ? 1 : 0]);
    const b = btn("count", sevs.slice(0, -1).map(count), el("span", "last", count(sevs.at(-1)), icon("chev", "chev")));
    answer("", opens(b, id, app, who, r.label));
  }
  return dl;
}
function rest(list, plain) {
  return el("div", "rest", el("div", "rk", plain ? null : icon("check"), plain ? "Services" : "À jour"),
    list.flatMap(s => [el("span", "rn", s.name), el("span", "ver", chip(s.tag), s.ver ? el("span", "nw", s.ver) : null)]));
}
// un service ou un plugin parmi plusieurs : une ligne, et le détail au toucher ; seul, son détail est déjà ouvert
function item(i, alone, down, dl, app) {
  const say = down && i.halt || i.say, more = dl(i.rows, i.name), fold = !alone && more;
  const line = [icon(KIND[i.kind][1]), el("span", "head", el("span", "it-n", i.name), version(i)), say ? sayLine(say, "", app, i.name) : null, fold ? icon("chev", "chev") : null];
  const body = more ? el("div", "it-d", more) : null, li = (...kids) => el("li", "k-" + i.kind, kids);
  if (!fold) return li(el("div", "it", line), body);
  const s = el("summary", "it", line), d = el("details", "", s, body); d.id = `${scope}-i-${i.name}`; s.id = d.id + "-s"; return li(d);
}
function sheet(d, down, app) {
  const keep = rows => (rows || []).filter(r => !(down && r.plan)), dl = (rows, who) => { const l = keep(rows); return l.length ? facts(l, app, who) : null; };
  return el("div", d.items ? "detail multi" : "detail", d.items ? el("ul", "items", d.items.map(i => item(i, d.items.length === 1, down, dl, app))) : null, dl(d.rows), d.rest ? rest(d.rest, d.plain) : null);
}
function row(a, down) {
  const [, ic, word] = KIND[a.kind], badge = el("span", "badge", icon(ic)), say = down && a.halt || a.say;
  if (isNew.has(a.name)) {
    const dot = el("span", "fresh"); dot.setAttribute("role", "img"); dot.setAttribute("aria-label", "nouveau depuis la dernière visite"); badge.append(el("span", "sr", word), dot);
  } else { badge.setAttribute("role", "img"); badge.setAttribute("aria-label", word); }
  const line = [badge, el("span", "head", el("span", "name", a.name), version(a)), say ? sayLine(say, "", hasFlaws(a) ? a.name : null) : null], cls = "row" + (say ? "" : " solo");
  if (!a.sheet) return el("div", `app ${cls} k-${a.kind}`, line);
  scope = "app-" + a.name; uid = 0;
  const sum = el("summary", cls, line, icon("chev", "chev")), d = el("details", "app k-" + a.kind, sum, sheet(a.sheet, down, a.name)); d.id = scope; sum.id = scope + "-s"; d.dataset.app = a.name;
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

// ── installations prévues : une ligne par vérification, l'heure puis ce qu'elle installera ──
function plan(events, count) {
  const list = el("ol", "plan"), card = el("div", "card", list); let drawn = null;
  const moment = (at, k) => k > 6 ? "le " + dmy(at) : k > 1 ? wday(at) : (k ? "demain" + NB : "") + hm(at);
  const what = e => {
    const b = btn("p-go", e.sec ? icon("shield") : null, e.app, e.name === e.app ? null : el("span", "", ` (${e.name})`), e.sec ? el("span", "sr", ", correctif de sécurité") : null);
    b.dataset.go = e.app; return b;
  };
  card.draw = () => {
    const n = now(), stops = [];
    for (const e of events) {
      const at = e.at * 1000, k = days(at, n), key = k > 1 ? "j" + k : k + hm(at); if (at <= n) continue;   // après demain, le jour suffit
      if (!stops.length || stops.at(-1).key !== key) stops.push({ key, at, k, list: [] });
      stops.at(-1).list.push(e);
    }
    const keys = stops.map(s => s.key).join(); if (keys === drawn) return;
    drawn = keys; count(stops.reduce((sum, s) => sum + s.list.length, 0));
    list.replaceChildren(...stops.map(({ at, k, list }) => el("li", "", el("b", "", moment(at, k)),
      el("span", "p-what", list.sort((a, b) => !!b.sec - !!a.sec).map(what)), el("span", "p-in", k > 1 ? "dans " + k + NB + "j" : live("in", at / 1000)))));
  };
  return card;
}

// ── page ───────────────────────────────────────────────────────────────────
const app = document.getElementById("app"), fav = document.querySelector("link[rel=icon]");
let data = null, raw = "", planCard = null, offline = 0, isNew = new Set(), opened = (Q.get("ouvert") || Q.get("open") || "").split(",").filter(Boolean);
const FAV = { red: "#bd3028", sec: "#bd3028", amber: "#a86a0c", blue: "#1a55bf", green: "#1a7a43", grey: "#535d69" };
function tab(title, tone, ic) {
  document.title = title;
  fav.setAttribute("href", "data:image/svg+xml," + encodeURIComponent(`<svg xmlns="${SVG}" viewBox="0 0 32 32"><rect width="32" height="32" rx="9" fill="${FAV[tone] || FAV.grey}"/><g transform="translate(4 4)" fill="none" stroke="#fff" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round">${(ICONS[ic] || []).map(d => `<path d="${d}"/>`).join("")}</g></svg>`));
}
// la commande utile quand il n'y a rien d'autre à faire : relancer, redémarrer, comprendre
const order = c => el("p", "order", tidy(c.label + " :"), " ", parts([{ k: "cmd", t: c.cmd }]));
const screen = (s, act) => { tab(s.title, s.tone, s.icon); scope = "ecran"; uid = 0; return [header({ ...s, parts: s.text ? [{ k: "text", t: s.text }] : null }), act ? order(act) : null]; };

function draw() {
  planCard = null;
  if (!data) return screen({ tone: "amber", icon: "warn", title: "Page déconnectée", text: "Nouvel essai dans quelques secondes." });
  if (data.screen) return screen(data.screen, data.screen.act);
  const s = data.snapshot, down = data.down, out = [], main = el("main");
  if (offline) {
    const b = el("div", "strip", icon("warn"), el("div", "", "Page déconnectée ", el("span", "", "· état reçu ", live("clock", data.now)))); b.setAttribute("role", "status"); out.push(b);
  }
  const v = down ? { count: 1, tone: "red", icon: "power", title: "dockbump ne tourne plus" } : s.verdict;
  tab((v.count ? `(${v.count}) ` : "") + "Mises à jour", v.tone, v.icon);
  const h = header(v, down ? null : live("fresh", s.end));
  if (down) { scope = "arret"; uid = 0; h.lastChild.append(el("p", "v-p", "Aucune vérification depuis ", live("stale", s.end))); out.push(h, order(down), el("p", "known", "Dernier état connu, ", live("clock", s.end))); } else out.push(h);
  for (const g of GROUPS) {
    if (g === "Sécurité" && s.plan && !down) {
      const n = el("span", "n"), sec = el("section", "", el("h2", "", "Installations prévues", n));
      planCard = plan(s.plan, k => { n.textContent = k; sec.hidden = !k; }); sec.append(planCard); main.append(sec); planCard.draw();
    }
    const l = s.apps.filter(a => KIND[a.kind][0] === g); if (!l.length) continue;
    const quiet = l.filter(a => a.kind === "ok" && !a.say), loud = l.filter(a => !quiet.includes(a)), alone = l.length === s.apps.length;
    main.append(el("section", "", alone ? null : el("h2", "", g, el("span", "n", String(l.length))), el("div", "card", loud.map(a => row(a, down)), quiet.length ? fold(quiet, !loud.length, down) : null)));
  }
  const off = unwatched(s.off); if (off) main.append(off);
  out.push(main, foot(s));
  return out;
}

// Redessine sans rien fermer : lignes ouvertes, focus et position de lecture sont gardés.
function render() {
  const open = [...document.querySelectorAll("details[open][id]")].map(d => d.id);
  const focus = document.activeElement && document.activeElement.id;
  const mark = scrollY > 0 && [...document.querySelectorAll(".app[id], .fold[id]")].find(e => e.offsetParent && e.getBoundingClientRect().bottom > 0), top = mark && mark.getBoundingClientRect().top;
  app.replaceChildren(...draw().filter(Boolean));
  const get = id => document.getElementById(id);
  for (const id of open) { const d = get(id); if (d && d.tagName === "DETAILS") d.open = true; }
  if (opened.length) {
    const all = opened.includes("tout");
    document.querySelectorAll(all ? "details" : "details.app").forEach(d => { if (all || opened.includes(d.dataset.app)) { d.open = true; const f = d.closest(".fold"); if (f) f.open = true; } });
    opened = [];
  }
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
// Le volet : toutes les failles d'une application, sur le côté, ou en bas sur téléphone. La page garde sa taille, quel que soit leur nombre.
function openFlaws({ flaws: name, who, label }, from) {
  const a = data.snapshot && data.snapshot.apps.find(x => x.name === name); if (!a || !hasFlaws(a) || document.querySelector(".flaws")) return;
  const body = el("div", "f-body"); let total = 0, aim = null;
  for (const u of [a.sheet, ...(a.sheet.items || [])]) {
    const rows = (u.rows || []).filter(r => r.vulns), here = u !== a.sheet && u.name === who; if (!rows.length) continue;
    if (u !== a.sheet) { const h = el("div", "f-who", el("h3", "", u.name), version(u)); body.append(h); if (here && !label) aim = h; }
    for (const r of rows) {
      const list = worst(r.vulns), noted = r.vulns.groups.flatMap(g => g.cited || []), n = list.length + noted.length, h = el("h4", "", r.label, el("span", "n", n));
      if (label === r.label && (here || !who)) aim = h;
      total += n; body.append(h, el("ul", "list", list.map(x => flaw(x.i, r.label.startsWith("Corrigée") ? null : x.fix)), noted.length ? cited(noted) : null));
    }
  }
  const h = el("h2", "", name, el("small", "", plural(total, "faille"))), x = btn("f-x", icon("x")), d = el("dialog", "flaws", el("header", "", h, x), body);
  h.id = "flaws-h"; d.setAttribute("aria-labelledby", h.id); x.setAttribute("aria-label", "Fermer");
  x.addEventListener("click", () => d.close());
  d.addEventListener("click", e => { if (e.target === d) d.close(); });   // un toucher à côté
  d.addEventListener("close", () => {
    d.remove(); if (history.state && history.state.flaws) history.back();
    const b = document.getElementById(from); if (b) b.focus({ preventScroll: true });          // la page a pu être redessinée entre-temps
  });
  document.body.append(d); d.showModal(); history.pushState({ flaws: 1 }, "");                 // « retour » ferme le volet, pas la page
  if (aim && aim !== body.firstChild) aim.scrollIntoView({ block: "start" });
}
if (history.state && history.state.flaws) history.replaceState(null, "");
addEventListener("popstate", () => { const d = document.querySelector(".flaws"); if (d) d.close(); });
const motion = () => matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";
function go(name) {                                          // d'une installation prévue à la ligne de l'application
  const d = document.getElementById("app-" + name); if (!d) return;
  d.open = true; d.classList.remove("flash"); void d.offsetWidth; d.classList.add("flash");
  d.scrollIntoView({ behavior: motion(), block: "start" }); d.querySelector("summary").focus({ preventScroll: true });
}
document.addEventListener("click", e => {
  const q = s => e.target.closest(s); let b;
  if (b = q("[data-flaws]")) { e.preventDefault(); return openFlaws(b.dataset, b.id); }       // dans la ligne : sans ouvrir la fiche
  if (b = q("[data-go]")) return go(b.dataset.go);
  if (b = q(".app[open] > summary")) { const d = b.parentElement; if (d.getBoundingClientRect().top < 0) requestAnimationFrame(() => d.scrollIntoView({ block: "start" })); return; }   // fermée d'en bas : on reste sur elle
});
document.addEventListener("visibilitychange", () => { if (!document.hidden) { tick(); load(); } });
setInterval(tick, TICK);
load();
})();

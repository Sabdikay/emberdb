"use strict";

// The page of the playground. The machine behind it, the database included,
// is a Go program: see page_js.go for the functions of emberdb used here.

const $ = id => document.getElementById(id);
const page = document.documentElement;

// In milliseconds:
const REST = 240;      // of the bank before each transfer
const READING = 1800;  // before the bank opens again after a power cut
const DARK = 600;      // the least time the lights stay out

const number = n => n.toLocaleString("en-US");
const plural = (n, what) => number(n) + " " + what + (n === 1 ? "" : "s");

function element(name, className, text) {
  const e = document.createElement(name);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text;
  return e;
}

// Drawing. The machine calls changed whenever something happens, and the next
// frame shows the state it is in then.

let waiting = false;

function changed() {
  if (waiting || page.dataset.power === "failed") return;
  waiting = true;
  requestAnimationFrame(() => {
    waiting = false;
    draw(emberdb.state());
  });
}

function draw(s) {
  light(s.power);
  $("breaker-label").textContent = s.power === "off" ? "Turn it back on" : "Cut the power";
  $("doing").textContent = s.power === "off" ? "What is left on the disk" : s.doing;
  s.files.forEach((f, i) => drawFile($("file-" + i), f.blocks, s.step && s.step.file === i ? s.step : null, s.power));
  drawBook(s);
  drawReport(s);
}

function light(power) {
  page.dataset.power = power;
  $("theme").content = power === "off" ? "#140d0a" : "#cbd0cc"; // the browser around the page
}

function drawFile(el, blocks, step, power) {
  const columns = getComputedStyle(el).gridTemplateColumns.split(" ").length;
  const writes = step && !step.sync;
  const end = Math.max(blocks.length, writes ? step.first + step.count : 0);
  const slots = Math.ceil(Math.max(end, +el.dataset.slots) / columns) * columns;
  while (el.children.length < slots) el.append(element("i"));
  while (el.children.length > slots) el.lastChild.remove();
  if (writes && step.count) el.style.setProperty("--each", step.takes / step.count + "ms");

  let torn = 0;
  for (let n = 0; n < slots; n++) {
    const slot = el.children[n], block = blocks[n];
    let look = "";
    if (block) look = block.part < 100 ? "torn" : block.kept ? "kept" : "risk";
    if (look === "torn") {
      torn++;
      slot.style.setProperty("--part", block.part + "%");
    }
    if (writes && n >= step.first && n < step.first + step.count) {
      slot.style.setProperty("--nth", n - step.first);
      look += " writing";
    } else if (step && step.sync && look === "risk") {
      look += " settling";
    } else if (!look && power === "off" && /risk|writing|lost/.test(slot.className)) {
      look = "lost";
    }
    if (slot.className !== look) slot.className = look;
  }
  const what = el.id === "file-0" ? plural(blocks.length, "page") : plural(blocks.length, "record");
  el.setAttribute("aria-label", what + (torn ? ", " + torn + " of them incomplete" : ""));
}

function drawBook(s) {
  const list = s.latest.slice().reverse();
  if (s.running) list.unshift(s.running);
  list.length = Math.min(list.length, 5);
  $("book").replaceChildren(...list.map(t => {
    const li = element("li");
    const state = element("span", "state");
    state.append(element("i", t === s.running ? "risk" : "kept"), t === s.running ? "not confirmed" : "confirmed");
    li.append(element("span", "id", t.id), element("span", "", t.payer + " pays " + t.payee), element("span", "amount", t.amount), state);
    return li;
  }));
  $("stuck").hidden = !s.stuck;
  if (s.stuck) $("stuck-text").textContent = "The bank has stopped: " + s.stuck + ".";
}

// The report speaks up when it changes, so it changes only when there is
// something new to say.
let said = null;

function drawReport(s) {
  let title = "", text = "";
  if (s.power === "off") {
    text = s.cut;
  } else if (s.power === "starting") {
    text = "The power is back, and the database is recovering.";
  } else if (s.verdict) {
    title = s.broken ? "Something was lost" : "Nothing confirmed was lost";
    text = s.verdict;
  } else {
    text = "Try to hit it in the middle of a write.";
  }
  if (said === title + text) return;
  said = title + text;
  report(title, text);
  if (s.cut || s.verdict) {
    const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
    $("report").scrollIntoView({ block: "nearest", behavior: calm ? "auto" : "smooth" });
  }
}

function report(title, text) {
  $("report").replaceChildren(...(title ? [element("h2", "", title)] : []), element("p", "", text));
}

// The breaker.

let opening = 0;    // timer that opens the bank
let lockedUntil = 0;

function openBank(after) {
  clearTimeout(opening);
  opening = setTimeout(() => emberdb.work(REST), after);
}

async function flip() {
  if (performance.now() < lockedUntil) return;
  if (page.dataset.power === "off") {
    await emberdb.on();
    if (emberdb.state().power === "on") openBank(READING);
    return;
  }
  clearTimeout(opening);
  lockedUntil = performance.now() + DARK;
  light("off");
  await emberdb.cut();
}

// A thousand cuts.

async function torture() {
  const button = $("torture"), tally = $("tally");
  button.disabled = true;
  tally.setAttribute("aria-live", "off");
  const counts = t => plural(t.cuts, "power cut") + ", " + number(t.recoveries) + " of them during recovery. ";
  const t = await emberdb.torture(1000, t => {
    tally.textContent = counts(t) + number(t.confirmed) + " transfers confirmed, none lost so far.";
  });
  tally.setAttribute("aria-live", "polite");
  tally.textContent = t.error
    ? "It broke after " + plural(t.cuts, "power cut") + ". " + t.error
    : counts(t) + number(t.confirmed) + " transfers were confirmed, and after every cut all of them were there.";
  button.textContent = "Do it again";
  button.disabled = false;
}

// The console.

async function runSQL() {
  const button = $("run"), results = $("results");
  if (button.disabled) return;
  button.disabled = true;
  button.textContent = "Running";
  const out = await emberdb.run($("sql").value);
  button.textContent = "Run";
  button.disabled = false;
  if (typeof out === "string") {
    results.replaceChildren(element("p", "error", sentence(out)));
  } else if (!out.length) {
    results.replaceChildren(element("p", "note", "There is no statement to run."));
  } else {
    results.replaceChildren(...out.map(o => result(o, out.length > 1)));
  }
}

const sentence = s => s[0].toUpperCase() + s.slice(1).replace(/\.?$/, ".");

function result(o, several) {
  const div = element("div", "result");
  if (several) div.append(element("pre", "", o.sql));
  if (o.error) {
    div.append(element("p", "error", sentence(o.error)));
    return div;
  }
  if (o.columns) div.append(table(o.columns, o.rows));
  div.append(element("p", "note", o.note));
  return div;
}

function table(columns, rows) {
  const isNumber = v => typeof v === "number" || typeof v === "bigint";
  const t = element("table"), head = t.createTHead().insertRow(), tbody = t.createTBody();
  columns.forEach((c, i) => {
    const th = element("th", rows.some(r => isNumber(r[i])) ? "number" : "", c);
    th.scope = "col";
    head.append(th);
  });
  for (const r of rows) {
    const tr = tbody.insertRow();
    for (const v of r) {
      tr.append(v === null ? element("td", "null", "NULL") : element("td", isNumber(v) ? "number" : "", String(v)));
    }
  }
  const div = element("div", "scroll");
  div.append(t);
  return div;
}

// Start.

async function start() {
  await emberdb.start(changed);
  changed();
  openBank(REST);
}

const buttons = ["breaker", "torture", "run", "over"];

async function load() {
  if (!window.WebAssembly) {
    fail("This page needs WebAssembly", "Your browser does not have it, or it is turned off. Lockdown Mode on an iPhone does that, for example.");
    return;
  }
  const go = new Go();
  const { instance } = await WebAssembly.instantiateStreaming(fetch("emberdb.wasm"), go.importObject);
  go.run(instance).then(() => fail("The database has stopped", "Reload the page to start over. If it happens again, please report it on GitHub."));
  await start();
  for (const id of buttons) $(id).disabled = false;
}

function fail(title, text) {
  light("failed");
  for (const id of buttons) $(id).disabled = true;
  report(title, text);
}

$("breaker").addEventListener("click", flip);
$("torture").addEventListener("click", torture);
$("over").addEventListener("click", start);
$("form").addEventListener("submit", e => {
  e.preventDefault();
  runSQL();
});
$("sql").addEventListener("keydown", e => {
  if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) runSQL();
});
$("examples").addEventListener("click", e => {
  const sql = e.target.dataset.sql;
  if (!sql) return;
  $("sql").value = sql;
  runSQL();
});
addEventListener("resize", () => { if (page.dataset.power !== "loading") changed(); });

for (const id of ["file-0", "file-1"]) drawFile($(id), [], null, "loading"); // to take their place
load().catch(err => fail("The database did not load", "Reload the page to try again. The browser says: " + sentence(err.message)));

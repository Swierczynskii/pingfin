package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTableToolsPaginationAndDualFooterJS(t *testing.T) {
	jsBytes, err := os.ReadFile(filepath.Join("static", "js", "table-tools.js"))
	if err != nil {
		t.Fatalf("read table-tools.js: %v", err)
	}
	if lines := strings.Count(string(jsBytes), "\n"); lines > 500 {
		t.Errorf("table-tools.js has %d lines, want <= 500", lines)
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}

	script := `
const assert = require("assert");
const fs = require("fs");
const vm = require("vm");

const code = fs.readFileSync("static/js/table-tools.js", "utf8");

function makeClassList(initial) {
  const set = new Set(initial || []);
  return {
    add(c) { set.add(c); },
    remove(c) { set.delete(c); },
    toggle(c, on) { if (on) set.add(c); else set.delete(c); },
    contains(c) { return set.has(c); },
  };
}

function makeEl(tag, opts) {
  opts = opts || {};
  const attrs = Object.assign({}, opts.attrs || {});
  const listeners = {};
  const el = {
    tagName: tag.toUpperCase(),
    dataset: Object.assign({}, opts.dataset || {}),
    hidden: Boolean(opts.hidden),
    disabled: Boolean(opts.disabled),
    open: opts.open !== undefined ? Boolean(opts.open) : true,
    value: opts.value || "",
    textContent: opts.textContent || "",
    classList: makeClassList(opts.classes || []),
    children: [],
    parentElement: null,
    nextElementSibling: null,
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null; },
    hasAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k); },
    addEventListener(ev, fn) {
      if (!listeners[ev]) listeners[ev] = [];
      listeners[ev].push(fn);
    },
    dispatch(ev) {
      (listeners[ev] || []).forEach((fn) => fn({ target: el }));
    },
    appendChild(child) {
      if (child.parentElement && child.parentElement.children) {
        const prevIdx = child.parentElement.children.indexOf(child);
        if (prevIdx >= 0) child.parentElement.children.splice(prevIdx, 1);
      }
      child.parentElement = el;
      el.children.push(child);
      for (let i = 0; i < el.children.length; i += 1) {
        el.children[i].nextElementSibling = el.children[i + 1] || null;
      }
      return child;
    },
    matches(sel) {
      if (sel === "table[data-sortable]") return el.tagName === "TABLE" && el.hasAttribute("data-sortable");
      if (sel === "table[data-paginate]") return el.tagName === "TABLE" && el.hasAttribute("data-paginate");
      if (sel === "[data-table-tools]") return el.hasAttribute("data-table-tools");
      if (sel === "[data-groups-tools]") return el.hasAttribute("data-groups-tools");
      if (sel === "[data-table-paginate-wrap]") return el.hasAttribute("data-table-paginate-wrap");
      if (sel === "[data-table-pagination]") return el.hasAttribute("data-table-pagination");
      if (sel === "[data-pagination-summary]") return el.hasAttribute("data-pagination-summary");
      if (sel === "[data-pagination-page]") return el.hasAttribute("data-pagination-page");
      if (sel === "[data-page-prev]") return el.hasAttribute("data-page-prev");
      if (sel === "[data-page-next]") return el.hasAttribute("data-page-next");
      if (sel === "[data-page-size]") return el.hasAttribute("data-page-size");
      if (sel === "[data-page-subtotal-row]") return el.hasAttribute("data-page-subtotal-row");
      if (sel === "[data-page-subtotal-label]") return el.hasAttribute("data-page-subtotal-label");
      if (sel === "[data-total-label]") return el.hasAttribute("data-total-label");
      if (sel === "[data-table-search]") return el.hasAttribute("data-table-search");
      if (sel === "[data-table-empty]") return el.hasAttribute("data-table-empty");
      if (sel === "[data-groups-container]") return el.hasAttribute("data-groups-container");
      if (sel === "[data-groups-search]") return el.hasAttribute("data-groups-search");
      if (sel === "[data-groups-empty]") return el.hasAttribute("data-groups-empty");
      if (sel === "details.group-block") return el.tagName === "DETAILS" && el.classList.contains("group-block");
      if (sel === "table") return el.tagName === "TABLE";
      if (sel === "button") return el.tagName === "BUTTON";
      if (sel === "th[data-sort-key]" || sel === "thead th[data-sort-key]") return el.tagName === "TH" && el.hasAttribute("data-sort-key");
      const m = sel.match(/^\[data-page-subtotal-col="([^"]+)"\]$/);
      if (m) return el.dataset.pageSubtotalCol === m[1];
      return false;
    },
    closest(sel) {
      let cur = el;
      while (cur) {
        if (cur.matches(sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
    querySelectorAll(sel) {
      const out = [];
      function walk(node) {
        node.children.forEach((c) => {
          if (c.matches(sel)) out.push(c);
          walk(c);
        });
      }
      walk(el);
      return out;
    },
    querySelector(sel) {
      return el.querySelectorAll(sel)[0] || null;
    },
  };
  return el;
}

function buildPositionsTable(rowsData, currency) {
  const wrap = makeEl("div", { attrs: { "data-table-paginate-wrap": "" } });
  const tableWrap = makeEl("div");
  const table = makeEl("table", {
    attrs: { "data-sortable": "", "data-paginate": "10" },
    dataset: {
      paginate: "10",
      currency: currency || "PLN",
      i18nShowing: "Showing __FROM__–__TO__ of __TOTAL__",
      i18nPageOf: "Page __PAGE__ / __TOTAL_PAGES__",
      i18nPageSubtotal: "Page (__FROM__–__TO__)",
    },
  });

  const thead = makeEl("thead");
  const headRow = makeEl("tr");
  const cols = [
    ["instrument", "text"],
    ["wrapper", "text"],
    ["quantity", "number"],
    ["avg_unit_cost", "number"],
    ["price", "number"],
    ["cost_basis", "number"],
    ["market_value", "number"],
    ["unrealized", "number"],
    ["dividends", "number"],
    ["fees", "number"],
    ["weight", "number"],
  ];
  const sortButtons = {};
  cols.forEach(([key, type]) => {
    const th = makeEl("th", {
      attrs: { "data-sort-key": key, "aria-sort": "none" },
      dataset: { sortKey: key, sortType: type },
    });
    const btn = makeEl("button");
    th.appendChild(btn);
    headRow.appendChild(th);
    sortButtons[key] = btn;
  });
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = makeEl("tbody");
  Object.defineProperty(tbody, "rows", { get() { return tbody.children; } });
  rowsData.forEach((r) => {
    const tr = makeEl("tr", { dataset: { searchText: r.ticker + " " + r.name } });
    const vals = [
      r.ticker.toLowerCase(),
      r.wrapper || "standard",
      String(r.qty || 1),
      String(r.avg || 100),
      String(r.price || 100),
      String(r.cost),
      String(r.value),
      String(r.unr),
      String(r.div),
      String(r.fee),
      String(r.weight),
    ];
    vals.forEach((v) => {
      tr.appendChild(makeEl("td", { dataset: { sortValue: v } }));
    });
    Object.defineProperty(tr, "cells", { get() { return tr.children; } });
    tbody.appendChild(tr);
  });
  table.appendChild(tbody);
  table.tBodies = [tbody];

  const tfoot = makeEl("tfoot");
  const subRow = makeEl("tr", { attrs: { "data-page-subtotal-row": "" }, hidden: true });
  const subLabel = makeEl("td", { attrs: { "data-page-subtotal-label": "" } });
  subRow.appendChild(subLabel);
  subRow.appendChild(makeEl("td"));
  const subCells = {};
  ["cost_basis", "market_value", "unrealized", "dividends", "fees", "weight"].forEach((k) => {
    const td = makeEl("td", { dataset: { pageSubtotalCol: k } });
    subRow.appendChild(td);
    subCells[k] = td;
  });
  tfoot.appendChild(subRow);

  const totalRow = makeEl("tr");
  const totalLabel = makeEl("td", {
    attrs: { "data-total-label": "" },
    dataset: { labelDefault: "Subtotal", labelPaginated: "Total" },
    textContent: "Subtotal",
  });
  totalRow.appendChild(totalLabel);
  tfoot.appendChild(totalRow);
  table.appendChild(tfoot);

  tableWrap.appendChild(table);
  wrap.appendChild(tableWrap);

  const nav = makeEl("nav", { attrs: { "data-table-pagination": "" }, hidden: true });
  const summary = makeEl("span", { attrs: { "data-pagination-summary": "" } });
  const pageText = makeEl("span", { attrs: { "data-pagination-page": "" } });
  const prevBtn = makeEl("button", { attrs: { "data-page-prev": "" }, disabled: true });
  const nextBtn = makeEl("button", { attrs: { "data-page-next": "" }, disabled: true });
  const sizeBtns = {};
  [10, 25, 50].forEach((sz) => {
    const b = makeEl("button", {
      attrs: { "data-page-size": String(sz), "aria-pressed": sz === 10 ? "true" : "false" },
      dataset: { pageSize: String(sz) },
      classes: sz === 10 ? ["is-active"] : [],
    });
    sizeBtns[sz] = b;
    nav.appendChild(b);
  });
  nav.appendChild(summary);
  nav.appendChild(prevBtn);
  nav.appendChild(pageText);
  nav.appendChild(nextBtn);
  wrap.appendChild(nav);

  return { wrap, table, tbody, sortButtons, subRow, subLabel, subCells, totalLabel, nav, summary, pageText, prevBtn, nextBtn, sizeBtns };
}

function makeSandbox() {
  const docListeners = {};
  const sandbox = {
    console,
    Array,
    Map,
    Set,
    Math,
    Number,
    Object,
    String,
    Boolean,
    parseFloat,
    parseInt,
    setTimeout,
    clearTimeout,
    document: {
      addEventListener(ev, fn) { docListeners[ev] = fn; },
      querySelectorAll() { return []; },
    },
    window: {},
  };
  sandbox.window.window = sandbox.window;
  vm.createContext(sandbox);
  vm.runInContext(code, sandbox);
  return sandbox.window.PingFinTableTools;
}

const tools = makeSandbox();

const rows27 = [];
for (let i = 1; i <= 27; i += 1) {
  rows27.push({
    ticker: "T" + String(i).padStart(2, "0"),
    name: i <= 12 ? "Alpha ETF " + i : "Beta Stock " + i,
    cost: 1000,
    value: (28 - i) * 100,
    unr: i <= 20 ? 100 : -50,
    div: 10,
    fee: 5,
    weight: 2.5,
  });
}

const flatRoot = makeEl("div");
const flatTools = makeEl("div", { attrs: { "data-table-tools": "" } });
const flatEmpty = makeEl("span", { attrs: { "data-table-empty": "" }, hidden: true });
const flatSearch = makeEl("input", { attrs: { "data-table-search": "" } });
flatTools.appendChild(flatEmpty);
flatTools.appendChild(flatSearch);
const flat = buildPositionsTable(rows27, "PLN");
flatRoot.appendChild(flatTools);
flatRoot.appendChild(flat.wrap);

tools.init(flatRoot);

function visibleTickers(tbody) {
  return tbody.rows.filter((r) => !r.hidden).map((r) => r.cells[0].dataset.sortValue);
}

assert.strictEqual(flat.nav.hidden, false);
assert.strictEqual(flat.summary.textContent, "Showing 1–10 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 3");
assert.strictEqual(flat.prevBtn.disabled, true);
assert.strictEqual(flat.nextBtn.disabled, false);
assert.deepStrictEqual(visibleTickers(flat.tbody), ["t01", "t02", "t03", "t04", "t05", "t06", "t07", "t08", "t09", "t10"]);

assert.strictEqual(flat.subRow.hidden, false);
assert.strictEqual(flat.subLabel.textContent, "Page (1–10)");
assert.strictEqual(flat.totalLabel.textContent, "Total");
assert.strictEqual(flat.subCells.cost_basis.textContent, "10 000.00 PLN");
assert.strictEqual(flat.subCells.market_value.textContent, "22 500.00 PLN");
assert.strictEqual(flat.subCells.unrealized.textContent, "+1 000.00 PLN");
assert.strictEqual(flat.subCells.unrealized.classList.contains("delta-gain"), true);
assert.strictEqual(flat.subCells.unrealized.classList.contains("delta-loss"), false);
assert.strictEqual(flat.subCells.dividends.textContent, "100.00 PLN");
assert.strictEqual(flat.subCells.fees.textContent, "50.00 PLN");
assert.strictEqual(flat.subCells.weight.textContent, "25.00%");

flat.nextBtn.dispatch("click");
assert.strictEqual(flat.summary.textContent, "Showing 11–20 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 2 / 3");
assert.strictEqual(flat.prevBtn.disabled, false);
assert.strictEqual(flat.nextBtn.disabled, false);
assert.strictEqual(flat.subLabel.textContent, "Page (11–20)");

flat.nextBtn.dispatch("click");
assert.strictEqual(flat.summary.textContent, "Showing 21–27 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 3 / 3");
assert.strictEqual(flat.prevBtn.disabled, false);
assert.strictEqual(flat.nextBtn.disabled, true);
assert.strictEqual(visibleTickers(flat.tbody).length, 7);
assert.strictEqual(flat.subLabel.textContent, "Page (21–27)");
assert.strictEqual(flat.subCells.unrealized.textContent, "-350.00 PLN");
assert.strictEqual(flat.subCells.unrealized.classList.contains("delta-loss"), true);
assert.strictEqual(flat.subCells.unrealized.classList.contains("delta-gain"), false);

flat.prevBtn.dispatch("click");
assert.strictEqual(flat.pageText.textContent, "Page 2 / 3");

flat.sortButtons.market_value.dispatch("click");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 3");
assert.strictEqual(flat.summary.textContent, "Showing 1–10 of 27");
assert.deepStrictEqual(visibleTickers(flat.tbody).slice(0, 3), ["t27", "t26", "t25"]);

flat.sizeBtns[25].dispatch("click");
assert.strictEqual(flat.sizeBtns[25].getAttribute("aria-pressed"), "true");
assert.strictEqual(flat.sizeBtns[10].getAttribute("aria-pressed"), "false");
assert.strictEqual(flat.summary.textContent, "Showing 1–25 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 2");
assert.strictEqual(visibleTickers(flat.tbody).length, 25);
assert.strictEqual(flat.subRow.hidden, false);

flat.sizeBtns[50].dispatch("click");
assert.strictEqual(flat.sizeBtns[50].getAttribute("aria-pressed"), "true");
assert.strictEqual(flat.nav.hidden, false);
assert.strictEqual(flat.summary.textContent, "Showing 1–27 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 1");
assert.strictEqual(flat.prevBtn.disabled, true);
assert.strictEqual(flat.nextBtn.disabled, true);
assert.strictEqual(flat.subRow.hidden, true);
assert.strictEqual(flat.totalLabel.textContent, "Subtotal");

flat.sizeBtns[10].dispatch("click");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 3");

flatSearch.value = "Alpha ETF";
flatSearch.dispatch("input");
assert.strictEqual(flat.nav.hidden, false);
assert.strictEqual(flat.summary.textContent, "Showing 1–10 of 12");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 2");
assert.strictEqual(flat.subRow.hidden, false);
assert.strictEqual(flatEmpty.hidden, true);

flatSearch.value = "T05";
flatSearch.dispatch("input");
assert.strictEqual(flat.nav.hidden, true);
assert.deepStrictEqual(visibleTickers(flat.tbody), ["t05"]);
assert.strictEqual(flat.subRow.hidden, false);
assert.strictEqual(flat.subLabel.textContent, "Page (1–1)");
assert.strictEqual(flat.totalLabel.textContent, "Total");

flatSearch.value = "";
flatSearch.dispatch("input");
assert.strictEqual(flat.nav.hidden, false);
assert.strictEqual(flat.summary.textContent, "Showing 1–10 of 27");
assert.strictEqual(flat.pageText.textContent, "Page 1 / 3");

const smallRoot = makeEl("div");
const small = buildPositionsTable(rows27.slice(0, 10), "USD");
smallRoot.appendChild(small.wrap);
tools.init(smallRoot);
assert.strictEqual(small.nav.hidden, true);
assert.strictEqual(small.subRow.hidden, true);
assert.strictEqual(small.totalLabel.textContent, "Subtotal");
assert.strictEqual(visibleTickers(small.tbody).length, 10);

const groupsRoot = makeEl("div");
const groupsTools = makeEl("div", { attrs: { "data-groups-tools": "" } });
const groupsEmpty = makeEl("span", { attrs: { "data-groups-empty": "" }, hidden: true });
const groupsSearch = makeEl("input", { attrs: { "data-groups-search": "" } });
groupsTools.appendChild(groupsEmpty);
groupsTools.appendChild(groupsSearch);
const groupsContainer = makeEl("div", { attrs: { "data-groups-container": "" } });

const blockBig = makeEl("details", { classes: ["group-block"], open: true });
const grpBig = buildPositionsTable(rows27.slice(0, 15), "PLN");
blockBig.appendChild(grpBig.wrap);

const blockSmall = makeEl("details", { classes: ["group-block"], open: true });
const grpSmall = buildPositionsTable(rows27.slice(15, 19), "PLN");
blockSmall.appendChild(grpSmall.wrap);

groupsContainer.appendChild(blockBig);
groupsContainer.appendChild(blockSmall);
groupsRoot.appendChild(groupsTools);
groupsRoot.appendChild(groupsContainer);

tools.init(groupsRoot);
assert.strictEqual(grpBig.nav.hidden, false);
assert.strictEqual(grpBig.summary.textContent, "Showing 1–10 of 15");
assert.strictEqual(grpBig.subRow.hidden, false);
assert.strictEqual(grpSmall.nav.hidden, true);
assert.strictEqual(grpSmall.subRow.hidden, true);

groupsSearch.value = "Alpha ETF";
groupsSearch.dispatch("input");
assert.strictEqual(blockBig.hidden, false);
assert.strictEqual(blockSmall.hidden, true);
assert.strictEqual(grpBig.nav.hidden, false);
assert.strictEqual(grpBig.summary.textContent, "Showing 1–10 of 12");
assert.strictEqual(groupsEmpty.hidden, true);

groupsSearch.value = "";
groupsSearch.dispatch("input");
assert.strictEqual(blockBig.hidden, false);
assert.strictEqual(blockSmall.hidden, false);
assert.strictEqual(grpBig.summary.textContent, "Showing 1–10 of 15");
assert.strictEqual(grpSmall.nav.hidden, true);
assert.strictEqual(visibleTickers(grpSmall.tbody).length, 4);
`

	cmd := exec.Command("node", "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node table-tools pagination test failed: %v\n%s", err, string(out))
	}
}

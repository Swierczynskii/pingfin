const ALLOWED_PAGE_SIZES = [10, 25, 50];
const MIN_PAGE_SIZE = 10;
const SUBTOTAL_COLUMNS = [
  "cost_basis",
  "market_value",
  "unrealized",
  "dividends",
  "fees",
  "weight",
];

export function toNumber(value: string | number | null | undefined): number {
  if (value === undefined || value === null) return NaN;
  const parsed = parseFloat(String(value).replace(",", "."));
  return Number.isFinite(parsed) ? parsed : NaN;
}

export function compareText(a: string | null | undefined, b: string | null | undefined): number {
  return String(a || "").localeCompare(String(b || ""), undefined, {
    sensitivity: "base",
    numeric: true,
  });
}

function roundHalfUp2(value: number): number {
  const sign = value < 0 ? -1 : 1;
  const rounded = Math.round((Math.abs(value) + Number.EPSILON) * 100) / 100;
  return rounded === 0 ? 0 : sign * rounded;
}

function groupThousands(digits: string): string {
  let out = "";
  const len = digits.length;
  for (let i = 0; i < len; i += 1) {
    if (i > 0 && (len - i) % 3 === 0) out += " ";
    out += digits.charAt(i);
  }
  return out;
}

function formatMoney(value: number, currency: string, signed: boolean): string {
  const safe = roundHalfUp2(value);
  const sign = safe < 0 ? "-" : signed && safe > 0 ? "+" : "";
  const fixed = Math.abs(safe).toFixed(2);
  const parts = fixed.split(".");
  const amount = sign + groupThousands(parts[0] ?? "0") + "." + (parts[1] ?? "00");
  return currency ? amount + " " + currency : amount;
}

function formatPercent(value: number): string {
  return roundHalfUp2(value).toFixed(2) + "%";
}

function fillTemplate(template: string | undefined, tokens: Record<string, string | number>): string {
  let result = String(template || "");
  Object.keys(tokens).forEach(function (key) {
    result = result.split(key).join(String(tokens[key]));
  });
  return result;
}

function buildColumnIndexMap(table: HTMLTableElement): Record<string, number> {
  const map: Record<string, number> = {};
  const headers = table.querySelectorAll<HTMLTableCellElement>("thead th[data-sort-key]");
  Array.from(headers).forEach(function (th) {
    const parent = th.parentElement;
    if (!parent) return;
    const idx = Array.from(parent.children).indexOf(th);
    const key = th.dataset.sortKey;
    if (idx >= 0 && key) map[key] = idx;
  });
  return map;
}

function findPaginationNav(table: HTMLTableElement): HTMLElement | null {
  let wrap: Element | null = null;
  if (table.closest) {
    wrap = table.closest("[data-table-paginate-wrap]");
  }
  if (!wrap) {
    let parent = table.parentElement;
    while (parent) {
      if (parent.hasAttribute && parent.hasAttribute("data-table-paginate-wrap")) {
        wrap = parent;
        break;
      }
      parent = parent.parentElement;
    }
  }
  return wrap && wrap.querySelector ? wrap.querySelector<HTMLElement>("[data-table-pagination]") : null;
}

function updateDualFooter(
  table: HTMLTableElement,
  colIndexByKey: Record<string, number>,
  visibleRows: HTMLTableRowElement[],
  totalAll: number,
  startIdx: number,
  endIdx: number
): void {
  const subtotalRow = table.querySelector<HTMLElement>("[data-page-subtotal-row]");
  const totalLabel = table.querySelector<HTMLElement>("[data-total-label]");
  const showSubtotal = visibleRows.length > 0 && visibleRows.length < totalAll;

  if (totalLabel) {
    const nextLabel = showSubtotal
      ? totalLabel.dataset.labelPaginated || totalLabel.dataset.labelDefault || ""
      : totalLabel.dataset.labelDefault || "";
    totalLabel.textContent = nextLabel;
  }

  if (!subtotalRow) return;
  subtotalRow.hidden = !showSubtotal;
  if (!showSubtotal) return;

  const subtotalLabel = subtotalRow.querySelector<HTMLElement>("[data-page-subtotal-label]");
  if (subtotalLabel) {
    subtotalLabel.textContent = fillTemplate(table.dataset.i18nPageSubtotal, {
      __FROM__: startIdx + 1,
      __TO__: endIdx,
    });
  }

  const currency = table.dataset.currency || "";
  SUBTOTAL_COLUMNS.forEach(function (key) {
    const cell = subtotalRow.querySelector<HTMLElement>('[data-page-subtotal-col="' + key + '"]');
    if (!cell) return;
    const colIdx = colIndexByKey[key];
    let sum = 0;
    if (colIdx !== undefined) {
      visibleRows.forEach(function (row) {
        const td = row.cells[colIdx];
        if (!td) return;
        const val = toNumber(td.dataset.sortValue);
        if (!Number.isNaN(val)) sum += val;
      });
    }
    if (key === "weight") {
      cell.textContent = formatPercent(sum);
      return;
    }
    if (key === "unrealized") {
      const rounded = roundHalfUp2(sum);
      cell.textContent = formatMoney(rounded, currency, true);
      if (cell.classList) {
        cell.classList.toggle("delta-gain", rounded > 0);
        cell.classList.toggle("delta-loss", rounded < 0);
      }
      return;
    }
    cell.textContent = formatMoney(sum, currency, false);
  });
}

export function initPagination(table: HTMLTableElement): void {
  if (table.dataset.tablePaginateInitialized === "true") return;
  table.dataset.tablePaginateInitialized = "true";

  const parsedDefault = parseInt(table.dataset.paginate || "", 10);
  let pageSize = ALLOWED_PAGE_SIZES.indexOf(parsedDefault) >= 0 ? parsedDefault : MIN_PAGE_SIZE;
  let currentPage = 1;

  const nav = findPaginationNav(table);
  const summaryEl = nav ? nav.querySelector<HTMLElement>("[data-pagination-summary]") : null;
  const pageEl = nav ? nav.querySelector<HTMLElement>("[data-pagination-page]") : null;
  const prevBtn = nav ? nav.querySelector<HTMLButtonElement>("[data-page-prev]") : null;
  const nextBtn = nav ? nav.querySelector<HTMLButtonElement>("[data-page-next]") : null;
  const sizeBtns = nav ? Array.from(nav.querySelectorAll<HTMLButtonElement>("[data-page-size]")) : [];
  const colIndexByKey = buildColumnIndexMap(table);

  function refresh(resetPage: boolean): void {
    const tbody = table.tBodies[0];
    if (!tbody) return;
    const allRows = Array.from(tbody.rows);
    const matchedRows = allRows.filter(function (row) {
      return row.dataset.filterHidden !== "true";
    });
    const totalAll = allRows.length;
    const totalMatched = matchedRows.length;
    const totalPages = Math.max(1, Math.ceil(totalMatched / pageSize));

    if (resetPage) {
      currentPage = 1;
    } else {
      currentPage = Math.min(Math.max(1, currentPage), totalPages);
    }

    const startIdx = (currentPage - 1) * pageSize;
    const endIdx = Math.min(startIdx + pageSize, totalMatched);

    allRows.forEach(function (row) {
      row.hidden = true;
    });
    const visibleRows: HTMLTableRowElement[] = [];
    for (let i = startIdx; i < endIdx; i += 1) {
      const row = matchedRows[i];
      if (!row) continue;
      row.hidden = false;
      visibleRows.push(row);
    }

    if (nav) {
      nav.hidden = totalMatched <= MIN_PAGE_SIZE;
      if (summaryEl) {
        summaryEl.textContent = fillTemplate(table.dataset.i18nShowing, {
          __FROM__: totalMatched === 0 ? 0 : startIdx + 1,
          __TO__: endIdx,
          __TOTAL__: totalMatched,
        });
      }
      if (pageEl) {
        pageEl.textContent = fillTemplate(table.dataset.i18nPageOf, {
          __PAGE__: currentPage,
          __TOTAL_PAGES__: totalPages,
        });
      }
      if (prevBtn) prevBtn.disabled = currentPage <= 1;
      if (nextBtn) nextBtn.disabled = currentPage >= totalPages;
      sizeBtns.forEach(function (btn) {
        const isActive = parseInt(btn.dataset.pageSize || "", 10) === pageSize;
        btn.setAttribute("aria-pressed", isActive ? "true" : "false");
        if (btn.classList) btn.classList.toggle("is-active", isActive);
      });
    }

    updateDualFooter(table, colIndexByKey, visibleRows, totalAll, startIdx, endIdx);
  }

  sizeBtns.forEach(function (btn) {
    btn.addEventListener("click", function () {
      const nextSize = parseInt(btn.dataset.pageSize || "", 10);
      if (ALLOWED_PAGE_SIZES.indexOf(nextSize) < 0) return;
      pageSize = nextSize;
      refresh(true);
    });
  });

  if (prevBtn) {
    prevBtn.addEventListener("click", function () {
      if (currentPage > 1) {
        currentPage -= 1;
        refresh(false);
      }
    });
  }

  if (nextBtn) {
    nextBtn.addEventListener("click", function () {
      const tbody = table.tBodies[0];
      if (!tbody) return;
      const matchedCount = Array.from(tbody.rows).filter(function (row) {
        return row.dataset.filterHidden !== "true";
      }).length;
      const totalPages = Math.max(1, Math.ceil(matchedCount / pageSize));
      if (currentPage < totalPages) {
        currentPage += 1;
        refresh(false);
      }
    });
  }

  table._pingfinPaginate = {
    refresh,
    getState: function () {
      return { page: currentPage, pageSize };
    },
  };

  refresh(true);
}

(() => {
  // internal/web/frontend/table_pagination.ts
  var ALLOWED_PAGE_SIZES = [10, 25, 50];
  var MIN_PAGE_SIZE = 10;
  var SUBTOTAL_COLUMNS = [
    "cost_basis",
    "market_value",
    "unrealized",
    "dividends",
    "fees",
    "weight"
  ];
  function toNumber(value) {
    if (value === undefined || value === null)
      return NaN;
    const parsed = parseFloat(String(value).replace(",", "."));
    return Number.isFinite(parsed) ? parsed : NaN;
  }
  function compareText(a, b) {
    return String(a || "").localeCompare(String(b || ""), undefined, {
      sensitivity: "base",
      numeric: true
    });
  }
  function roundHalfUp2(value) {
    const sign = value < 0 ? -1 : 1;
    const rounded = Math.round((Math.abs(value) + Number.EPSILON) * 100) / 100;
    return rounded === 0 ? 0 : sign * rounded;
  }
  function groupThousands(digits) {
    let out = "";
    const len = digits.length;
    for (let i = 0;i < len; i += 1) {
      if (i > 0 && (len - i) % 3 === 0)
        out += " ";
      out += digits.charAt(i);
    }
    return out;
  }
  function formatMoney(value, currency, signed) {
    const safe = roundHalfUp2(value);
    const sign = safe < 0 ? "-" : signed && safe > 0 ? "+" : "";
    const fixed = Math.abs(safe).toFixed(2);
    const parts = fixed.split(".");
    const amount = sign + groupThousands(parts[0] ?? "0") + "." + (parts[1] ?? "00");
    return currency ? amount + " " + currency : amount;
  }
  function formatPercent(value) {
    return roundHalfUp2(value).toFixed(2) + "%";
  }
  function fillTemplate(template, tokens) {
    let result = String(template || "");
    Object.keys(tokens).forEach(function(key) {
      result = result.split(key).join(String(tokens[key]));
    });
    return result;
  }
  function buildColumnIndexMap(table) {
    const map = {};
    const headers = table.querySelectorAll("thead th[data-sort-key]");
    Array.from(headers).forEach(function(th) {
      const parent = th.parentElement;
      if (!parent)
        return;
      const idx = Array.from(parent.children).indexOf(th);
      const key = th.dataset.sortKey;
      if (idx >= 0 && key)
        map[key] = idx;
    });
    return map;
  }
  function findPaginationNav(table) {
    let wrap = null;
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
    return wrap && wrap.querySelector ? wrap.querySelector("[data-table-pagination]") : null;
  }
  function updateDualFooter(table, colIndexByKey, visibleRows, totalAll, startIdx, endIdx) {
    const subtotalRow = table.querySelector("[data-page-subtotal-row]");
    const totalLabel = table.querySelector("[data-total-label]");
    const showSubtotal = visibleRows.length > 0 && visibleRows.length < totalAll;
    if (totalLabel) {
      const nextLabel = showSubtotal ? totalLabel.dataset.labelPaginated || totalLabel.dataset.labelDefault || "" : totalLabel.dataset.labelDefault || "";
      totalLabel.textContent = nextLabel;
    }
    if (!subtotalRow)
      return;
    subtotalRow.hidden = !showSubtotal;
    if (!showSubtotal)
      return;
    const subtotalLabel = subtotalRow.querySelector("[data-page-subtotal-label]");
    if (subtotalLabel) {
      subtotalLabel.textContent = fillTemplate(table.dataset.i18nPageSubtotal, {
        __FROM__: startIdx + 1,
        __TO__: endIdx
      });
    }
    const currency = table.dataset.currency || "";
    SUBTOTAL_COLUMNS.forEach(function(key) {
      const cell = subtotalRow.querySelector('[data-page-subtotal-col="' + key + '"]');
      if (!cell)
        return;
      const colIdx = colIndexByKey[key];
      let sum = 0;
      if (colIdx !== undefined) {
        visibleRows.forEach(function(row) {
          const td = row.cells[colIdx];
          if (!td)
            return;
          const val = toNumber(td.dataset.sortValue);
          if (!Number.isNaN(val))
            sum += val;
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
  function initPagination(table) {
    if (table.dataset.tablePaginateInitialized === "true")
      return;
    table.dataset.tablePaginateInitialized = "true";
    const parsedDefault = parseInt(table.dataset.paginate || "", 10);
    let pageSize = ALLOWED_PAGE_SIZES.indexOf(parsedDefault) >= 0 ? parsedDefault : MIN_PAGE_SIZE;
    let currentPage = 1;
    const nav = findPaginationNav(table);
    const summaryEl = nav ? nav.querySelector("[data-pagination-summary]") : null;
    const pageEl = nav ? nav.querySelector("[data-pagination-page]") : null;
    const prevBtn = nav ? nav.querySelector("[data-page-prev]") : null;
    const nextBtn = nav ? nav.querySelector("[data-page-next]") : null;
    const sizeBtns = nav ? Array.from(nav.querySelectorAll("[data-page-size]")) : [];
    const colIndexByKey = buildColumnIndexMap(table);
    function refresh(resetPage) {
      const tbody = table.tBodies[0];
      if (!tbody)
        return;
      const allRows = Array.from(tbody.rows);
      const matchedRows = allRows.filter(function(row) {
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
      allRows.forEach(function(row) {
        row.hidden = true;
      });
      const visibleRows = [];
      for (let i = startIdx;i < endIdx; i += 1) {
        const row = matchedRows[i];
        if (!row)
          continue;
        row.hidden = false;
        visibleRows.push(row);
      }
      if (nav) {
        nav.hidden = totalMatched <= MIN_PAGE_SIZE;
        if (summaryEl) {
          summaryEl.textContent = fillTemplate(table.dataset.i18nShowing, {
            __FROM__: totalMatched === 0 ? 0 : startIdx + 1,
            __TO__: endIdx,
            __TOTAL__: totalMatched
          });
        }
        if (pageEl) {
          pageEl.textContent = fillTemplate(table.dataset.i18nPageOf, {
            __PAGE__: currentPage,
            __TOTAL_PAGES__: totalPages
          });
        }
        if (prevBtn)
          prevBtn.disabled = currentPage <= 1;
        if (nextBtn)
          nextBtn.disabled = currentPage >= totalPages;
        sizeBtns.forEach(function(btn) {
          const isActive = parseInt(btn.dataset.pageSize || "", 10) === pageSize;
          btn.setAttribute("aria-pressed", isActive ? "true" : "false");
          if (btn.classList)
            btn.classList.toggle("is-active", isActive);
        });
      }
      updateDualFooter(table, colIndexByKey, visibleRows, totalAll, startIdx, endIdx);
    }
    sizeBtns.forEach(function(btn) {
      btn.addEventListener("click", function() {
        const nextSize = parseInt(btn.dataset.pageSize || "", 10);
        if (ALLOWED_PAGE_SIZES.indexOf(nextSize) < 0)
          return;
        pageSize = nextSize;
        refresh(true);
      });
    });
    if (prevBtn) {
      prevBtn.addEventListener("click", function() {
        if (currentPage > 1) {
          currentPage -= 1;
          refresh(false);
        }
      });
    }
    if (nextBtn) {
      nextBtn.addEventListener("click", function() {
        const tbody = table.tBodies[0];
        if (!tbody)
          return;
        const matchedCount = Array.from(tbody.rows).filter(function(row) {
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
      getState: function() {
        return { page: currentPage, pageSize };
      }
    };
    refresh(true);
  }

  // internal/web/frontend/table-tools.ts
  function sortTable(table, th) {
    const tbody = table.tBodies[0];
    const headerRow = th.parentElement;
    if (!tbody || !headerRow)
      return;
    const headers = Array.from(headerRow.children);
    const index = headers.indexOf(th);
    const type = th.dataset.sortType || "text";
    const key = th.dataset.sortKey || "";
    const nextDirection = table.dataset.sortKey === key && table.dataset.sortDir === "ascending" ? "descending" : "ascending";
    const rows = Array.from(tbody.rows);
    rows.sort(function(rowA, rowB) {
      const cellA = rowA.cells[index];
      const cellB = rowB.cells[index];
      const valueA = cellA ? cellA.dataset.sortValue : "";
      const valueB = cellB ? cellB.dataset.sortValue : "";
      if (type === "number") {
        const numberA = toNumber(valueA);
        const numberB = toNumber(valueB);
        const missingA = Number.isNaN(numberA);
        const missingB = Number.isNaN(numberB);
        if (missingA !== missingB)
          return missingA ? 1 : -1;
        if (missingA && missingB)
          return 0;
        const diff = numberA - numberB;
        return nextDirection === "descending" ? -diff : diff;
      }
      const result = compareText(valueA, valueB);
      return nextDirection === "descending" ? -result : result;
    });
    rows.forEach(function(row) {
      tbody.appendChild(row);
    });
    headers.forEach(function(header) {
      if (header.hasAttribute("data-sort-key")) {
        header.setAttribute("aria-sort", header === th ? nextDirection : "none");
      }
    });
    table.dataset.sortKey = key;
    table.dataset.sortDir = nextDirection;
    if (table._pingfinPaginate) {
      table._pingfinPaginate.refresh(true);
    }
  }
  function findTable(tools) {
    let node = tools.nextElementSibling;
    while (node) {
      if (node.tagName === "TABLE")
        return node;
      if (node.querySelector) {
        const nested = node.querySelector("table[data-sortable]");
        if (nested)
          return nested;
      }
      node = node.nextElementSibling;
    }
    return null;
  }
  function initTools(tools) {
    if (tools.dataset.tableToolsInitialized === "true")
      return;
    const table = findTable(tools);
    const input = tools.querySelector("[data-table-search]");
    if (!table || !input)
      return;
    tools.dataset.tableToolsInitialized = "true";
    const empty = tools.querySelector("[data-table-empty]");
    function applyFilter() {
      if (!table || !input)
        return;
      const tbody = table.tBodies[0];
      if (!tbody)
        return;
      const term = input.value.trim().toLocaleLowerCase();
      let visible = 0;
      Array.from(tbody.rows).forEach(function(row) {
        const haystack = (row.dataset.searchText || row.textContent || "").toLocaleLowerCase();
        const matches = !term || haystack.includes(term);
        if (table._pingfinPaginate) {
          if (matches) {
            delete row.dataset.filterHidden;
          } else {
            row.dataset.filterHidden = "true";
          }
        } else {
          row.hidden = !matches;
        }
        if (matches)
          visible += 1;
      });
      if (table._pingfinPaginate) {
        table._pingfinPaginate.refresh(true);
      }
      if (empty) {
        empty.hidden = visible > 0 || term === "";
      }
    }
    input.addEventListener("input", applyFilter);
  }
  function initTable(table) {
    if (table.dataset.tableSortInitialized === "true")
      return;
    table.dataset.tableSortInitialized = "true";
    Array.from(table.querySelectorAll("th[data-sort-key]")).forEach(function(th) {
      if (!th.hasAttribute("aria-sort"))
        th.setAttribute("aria-sort", "none");
      const button = th.querySelector("button");
      if (button) {
        button.addEventListener("click", function() {
          sortTable(table, th);
        });
      }
    });
  }
  function findGroupsContainer(tools) {
    let node = tools.nextElementSibling;
    while (node) {
      if (node.hasAttribute && node.hasAttribute("data-groups-container"))
        return node;
      if (node.querySelector) {
        const nested = node.querySelector("[data-groups-container]");
        if (nested)
          return nested;
      }
      node = node.nextElementSibling;
    }
    return null;
  }
  function initGroupsTools(tools) {
    if (tools.dataset.groupsToolsInitialized === "true")
      return;
    const container = findGroupsContainer(tools);
    const input = tools.querySelector("[data-groups-search]");
    if (!container || !input)
      return;
    tools.dataset.groupsToolsInitialized = "true";
    const empty = tools.querySelector("[data-groups-empty]");
    let savedOpen = null;
    let clearTimer = null;
    function applyFilter() {
      if (!container || !input)
        return;
      const blocks = Array.from(container.querySelectorAll("details.group-block"));
      const term = input.value.trim().toLocaleLowerCase();
      if (clearTimer !== null) {
        clearTimeout(clearTimer);
        clearTimer = null;
      }
      if (term !== "") {
        if (savedOpen === null) {
          savedOpen = new Map;
          blocks.forEach(function(block) {
            savedOpen?.set(block, block.open);
          });
        }
        container.dataset.groupSearchActive = "true";
        let totalVisible = 0;
        blocks.forEach(function(block) {
          const table = block.querySelector("table");
          const tbody = table ? table.tBodies[0] : null;
          let groupVisible = 0;
          if (tbody && table) {
            Array.from(tbody.rows).forEach(function(row) {
              const haystack = (row.dataset.searchText || row.textContent || "").toLocaleLowerCase();
              const matches = haystack.includes(term);
              if (table._pingfinPaginate) {
                if (matches) {
                  delete row.dataset.filterHidden;
                } else {
                  row.dataset.filterHidden = "true";
                }
              } else {
                row.hidden = !matches;
              }
              if (matches)
                groupVisible += 1;
            });
            if (table._pingfinPaginate) {
              table._pingfinPaginate.refresh(true);
            }
          }
          block.hidden = groupVisible === 0;
          if (groupVisible > 0) {
            block.open = true;
          }
          totalVisible += groupVisible;
        });
        if (empty) {
          empty.hidden = totalVisible > 0;
        }
        return;
      }
      blocks.forEach(function(block) {
        const table = block.querySelector("table");
        const tbody = table ? table.tBodies[0] : null;
        if (tbody && table) {
          Array.from(tbody.rows).forEach(function(row) {
            if (table._pingfinPaginate) {
              delete row.dataset.filterHidden;
            } else {
              row.hidden = false;
            }
          });
          if (table._pingfinPaginate) {
            table._pingfinPaginate.refresh(true);
          }
        }
        block.hidden = false;
        if (savedOpen && savedOpen.has(block)) {
          block.open = Boolean(savedOpen.get(block));
        }
      });
      savedOpen = null;
      clearTimer = setTimeout(function() {
        delete container.dataset.groupSearchActive;
        clearTimer = null;
      }, 0);
      if (empty) {
        empty.hidden = true;
      }
    }
    input.addEventListener("input", applyFilter);
  }
  function initRoot(root) {
    const scope = root && "querySelectorAll" in root ? root : document;
    function run(selector, callback) {
      if ("matches" in scope && typeof scope.matches === "function" && scope.matches(selector)) {
        callback(scope);
      }
      scope.querySelectorAll(selector).forEach(callback);
    }
    run("table[data-sortable]", initTable);
    run("table[data-paginate]", initPagination);
    run("[data-table-tools]", initTools);
    run("[data-groups-tools]", initGroupsTools);
  }
  document.addEventListener("DOMContentLoaded", function() {
    initRoot(document);
  });
  document.addEventListener("htmx:afterSwap", function(event) {
    initRoot(event.target || document);
  });
  window.PingFinTableTools = { init: initRoot };
})();

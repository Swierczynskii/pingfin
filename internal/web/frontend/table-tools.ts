import { compareText, initPagination, toNumber } from "./table_pagination";

function sortTable(table: HTMLTableElement, th: HTMLTableCellElement): void {
  const tbody = table.tBodies[0];
  const headerRow = th.parentElement;
  if (!tbody || !headerRow) return;
  const headers = Array.from(headerRow.children);
  const index = headers.indexOf(th);
  const type = th.dataset.sortType || "text";
  const key = th.dataset.sortKey || "";
  const nextDirection =
    table.dataset.sortKey === key && table.dataset.sortDir === "ascending"
      ? "descending"
      : "ascending";
  const rows = Array.from(tbody.rows);
  rows.sort(function (rowA, rowB) {
    const cellA = rowA.cells[index];
    const cellB = rowB.cells[index];
    const valueA = cellA ? cellA.dataset.sortValue : "";
    const valueB = cellB ? cellB.dataset.sortValue : "";
    if (type === "number") {
      const numberA = toNumber(valueA);
      const numberB = toNumber(valueB);
      const missingA = Number.isNaN(numberA);
      const missingB = Number.isNaN(numberB);
      if (missingA !== missingB) return missingA ? 1 : -1;
      if (missingA && missingB) return 0;
      const diff = numberA - numberB;
      return nextDirection === "descending" ? -diff : diff;
    }
    const result = compareText(valueA, valueB);
    return nextDirection === "descending" ? -result : result;
  });
  rows.forEach(function (row) {
    tbody.appendChild(row);
  });
  headers.forEach(function (header) {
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

function findTable(tools: HTMLElement): HTMLTableElement | null {
  let node = tools.nextElementSibling;
  while (node) {
    if (node.tagName === "TABLE") return node as HTMLTableElement;
    if (node.querySelector) {
      const nested = node.querySelector<HTMLTableElement>("table[data-sortable]");
      if (nested) return nested;
    }
    node = node.nextElementSibling;
  }
  return null;
}

function initTools(tools: HTMLElement): void {
  if (tools.dataset.tableToolsInitialized === "true") return;
  const table = findTable(tools);
  const input = tools.querySelector<HTMLInputElement>("[data-table-search]");
  if (!table || !input) return;
  tools.dataset.tableToolsInitialized = "true";
  const empty = tools.querySelector<HTMLElement>("[data-table-empty]");
  function applyFilter(): void {
    if (!table || !input) return;
    const tbody = table.tBodies[0];
    if (!tbody) return;
    const term = input.value.trim().toLocaleLowerCase();
    let visible = 0;
    Array.from(tbody.rows).forEach(function (row) {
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
      if (matches) visible += 1;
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

function initTable(table: HTMLTableElement): void {
  if (table.dataset.tableSortInitialized === "true") return;
  table.dataset.tableSortInitialized = "true";
  Array.from(table.querySelectorAll<HTMLTableCellElement>("th[data-sort-key]")).forEach(function (th) {
    if (!th.hasAttribute("aria-sort")) th.setAttribute("aria-sort", "none");
    const button = th.querySelector("button");
    if (button) {
      button.addEventListener("click", function () {
        sortTable(table, th);
      });
    }
  });
}

function findGroupsContainer(tools: HTMLElement): HTMLElement | null {
  let node = tools.nextElementSibling;
  while (node) {
    if (node.hasAttribute && node.hasAttribute("data-groups-container")) return node as HTMLElement;
    if (node.querySelector) {
      const nested = node.querySelector<HTMLElement>("[data-groups-container]");
      if (nested) return nested;
    }
    node = node.nextElementSibling;
  }
  return null;
}

function initGroupsTools(tools: HTMLElement): void {
  if (tools.dataset.groupsToolsInitialized === "true") return;
  const container = findGroupsContainer(tools);
  const input = tools.querySelector<HTMLInputElement>("[data-groups-search]");
  if (!container || !input) return;
  tools.dataset.groupsToolsInitialized = "true";
  const empty = tools.querySelector<HTMLElement>("[data-groups-empty]");
  let savedOpen: Map<HTMLDetailsElement, boolean> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;

  function applyFilter(): void {
    if (!container || !input) return;
    const blocks = Array.from(container.querySelectorAll<HTMLDetailsElement>("details.group-block"));
    const term = input.value.trim().toLocaleLowerCase();
    if (clearTimer !== null) {
      clearTimeout(clearTimer);
      clearTimer = null;
    }
    if (term !== "") {
      if (savedOpen === null) {
        savedOpen = new Map<HTMLDetailsElement, boolean>();
        blocks.forEach(function (block) {
          savedOpen?.set(block, block.open);
        });
      }
      container.dataset.groupSearchActive = "true";
      let totalVisible = 0;
      blocks.forEach(function (block) {
        const table = block.querySelector<HTMLTableElement>("table");
        const tbody = table ? table.tBodies[0] : null;
        let groupVisible = 0;
        if (tbody && table) {
          Array.from(tbody.rows).forEach(function (row) {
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
            if (matches) groupVisible += 1;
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

    blocks.forEach(function (block) {
      const table = block.querySelector<HTMLTableElement>("table");
      const tbody = table ? table.tBodies[0] : null;
      if (tbody && table) {
        Array.from(tbody.rows).forEach(function (row) {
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
    clearTimer = setTimeout(function () {
      delete container.dataset.groupSearchActive;
      clearTimer = null;
    }, 0);
    if (empty) {
      empty.hidden = true;
    }
  }

  input.addEventListener("input", applyFilter);
}

function initRoot(root?: ParentNode | Element | null): void {
  const scope: ParentNode = root && "querySelectorAll" in root ? root : document;
  function run<T extends Element>(selector: string, callback: (el: T) => void): void {
    if ("matches" in scope && typeof scope.matches === "function" && scope.matches(selector)) {
      callback(scope as unknown as T);
    }
    scope.querySelectorAll<T>(selector).forEach(callback);
  }
  run<HTMLTableElement>("table[data-sortable]", initTable);
  run<HTMLTableElement>("table[data-paginate]", initPagination);
  run<HTMLElement>("[data-table-tools]", initTools);
  run<HTMLElement>("[data-groups-tools]", initGroupsTools);
}

document.addEventListener("DOMContentLoaded", function () {
  initRoot(document);
});
document.addEventListener("htmx:afterSwap", function (event) {
  initRoot((event.target as Element | null) || document);
});

window.PingFinTableTools = { init: initRoot };

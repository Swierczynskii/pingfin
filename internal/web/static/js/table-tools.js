(function (global) {
  function toNumber(value) {
    if (value === undefined || value === null) return NaN;
    const parsed = parseFloat(String(value).replace(",", "."));
    return Number.isFinite(parsed) ? parsed : NaN;
  }

  function compareText(a, b) {
    return String(a || "").localeCompare(String(b || ""), undefined, {
      sensitivity: "base",
      numeric: true,
    });
  }

  function sortTable(table, th) {
    const tbody = table.tBodies[0];
    if (!tbody) return;
    const headers = Array.from(th.parentElement.children);
    const index = headers.indexOf(th);
    const type = th.dataset.sortType || "text";
    const key = th.dataset.sortKey || "";
    const nextDirection =
      table.dataset.sortKey === key && table.dataset.sortDir === "ascending"
        ? "descending"
        : "ascending";
    const rows = Array.from(tbody.rows);
    rows.sort(function (rowA, rowB) {
      const valueA = rowA.cells[index] ? rowA.cells[index].dataset.sortValue : "";
      const valueB = rowB.cells[index] ? rowB.cells[index].dataset.sortValue : "";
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
  }

  function findTable(tools) {
    let node = tools.nextElementSibling;
    while (node) {
      if (node.tagName === "TABLE") return node;
      if (node.querySelector) {
        const nested = node.querySelector("table[data-sortable]");
        if (nested) return nested;
      }
      node = node.nextElementSibling;
    }
    return null;
  }

  function initTools(tools) {
    if (tools.dataset.tableToolsInitialized === "true") return;
    const table = findTable(tools);
    const input = tools.querySelector("[data-table-search]");
    if (!table || !input) return;
    tools.dataset.tableToolsInitialized = "true";
    const empty = tools.querySelector("[data-table-empty]");
    function applyFilter() {
      const tbody = table.tBodies[0];
      if (!tbody) return;
      const term = input.value.trim().toLocaleLowerCase();
      let visible = 0;
      Array.from(tbody.rows).forEach(function (row) {
        const haystack = (row.dataset.searchText || row.textContent || "").toLocaleLowerCase();
        const matches = !term || haystack.includes(term);
        row.hidden = !matches;
        if (matches) visible += 1;
      });
      if (empty) {
        empty.hidden = visible > 0 || term === "";
      }
    }
    input.addEventListener("input", applyFilter);
  }

  function initTable(table) {
    if (table.dataset.tableSortInitialized === "true") return;
    table.dataset.tableSortInitialized = "true";
    Array.from(table.querySelectorAll("th[data-sort-key]")).forEach(function (th) {
      if (!th.hasAttribute("aria-sort")) th.setAttribute("aria-sort", "none");
      const button = th.querySelector("button");
      if (button) {
        button.addEventListener("click", function () {
          sortTable(table, th);
        });
      }
    });
  }

  function findGroupsContainer(tools) {
    let node = tools.nextElementSibling;
    while (node) {
      if (node.hasAttribute && node.hasAttribute("data-groups-container")) return node;
      if (node.querySelector) {
        const nested = node.querySelector("[data-groups-container]");
        if (nested) return nested;
      }
      node = node.nextElementSibling;
    }
    return null;
  }

  function initGroupsTools(tools) {
    if (tools.dataset.groupsToolsInitialized === "true") return;
    const container = findGroupsContainer(tools);
    const input = tools.querySelector("[data-groups-search]");
    if (!container || !input) return;
    tools.dataset.groupsToolsInitialized = "true";
    const empty = tools.querySelector("[data-groups-empty]");
    let savedOpen = null;
    let clearTimer = null;

    function applyFilter() {
      const blocks = Array.from(container.querySelectorAll("details.group-block"));
      const term = input.value.trim().toLocaleLowerCase();
      if (clearTimer !== null) {
        clearTimeout(clearTimer);
        clearTimer = null;
      }
      if (term !== "") {
        if (savedOpen === null) {
          savedOpen = new Map();
          blocks.forEach(function (block) {
            savedOpen.set(block, block.open);
          });
        }
        container.dataset.groupSearchActive = "true";
        let totalVisible = 0;
        blocks.forEach(function (block) {
          const table = block.querySelector("table");
          const tbody = table ? table.tBodies[0] : null;
          let groupVisible = 0;
          if (tbody) {
            Array.from(tbody.rows).forEach(function (row) {
              const haystack = (row.dataset.searchText || row.textContent || "").toLocaleLowerCase();
              const matches = haystack.includes(term);
              row.hidden = !matches;
              if (matches) groupVisible += 1;
            });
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
        const table = block.querySelector("table");
        const tbody = table ? table.tBodies[0] : null;
        if (tbody) {
          Array.from(tbody.rows).forEach(function (row) {
            row.hidden = false;
          });
        }
        block.hidden = false;
        if (savedOpen && savedOpen.has(block)) {
          block.open = savedOpen.get(block);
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

  function initRoot(root) {
    const scope = root && root.querySelectorAll ? root : document;
    function run(selector, callback) {
      if (scope.matches && scope.matches(selector)) callback(scope);
      scope.querySelectorAll(selector).forEach(callback);
    }
    run("table[data-sortable]", initTable);
    run("[data-table-tools]", initTools);
    run("[data-groups-tools]", initGroupsTools);
  }

  document.addEventListener("DOMContentLoaded", function () {
    initRoot(document);
  });
  document.addEventListener("htmx:afterSwap", function (event) {
    initRoot(event.target || document);
  });

  global.PingFinTableTools = { init: initRoot };
})(window);

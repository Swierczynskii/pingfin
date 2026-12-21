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

  function initRoot(root) {
    const scope = root && root.querySelectorAll ? root : document;
    function run(selector, callback) {
      if (scope.matches && scope.matches(selector)) callback(scope);
      scope.querySelectorAll(selector).forEach(callback);
    }
    run("table[data-sortable]", initTable);
    run("[data-table-tools]", initTools);
  }

  document.addEventListener("DOMContentLoaded", function () {
    initRoot(document);
  });
  document.addEventListener("htmx:afterSwap", function (event) {
    initRoot(event.target || document);
  });

  global.PingFinTableTools = { init: initRoot };
})(window);

(() => {
  // internal/web/frontend/investments-groups.ts
  var GROUP_STATE_KEY = "pingfin.investments.collapsedGroups";
  function readCollapsedGroups() {
    try {
      const raw = window.sessionStorage.getItem(GROUP_STATE_KEY);
      const parsed = raw ? JSON.parse(raw) : [];
      return new Set(Array.isArray(parsed) ? parsed.filter((v) => typeof v === "string") : []);
    } catch {
      return new Set;
    }
  }
  function writeCollapsedGroups(set) {
    try {
      window.sessionStorage.setItem(GROUP_STATE_KEY, JSON.stringify(Array.from(set)));
    } catch {}
  }
  function initCollapsibleGroups() {
    const container = document.querySelector("[data-groups-container]");
    if (!container)
      return;
    const blocks = Array.from(container.querySelectorAll("details.group-block[data-group-key]"));
    const collapsed = readCollapsedGroups();
    let isSyncingGroups = false;
    let syncTimer = null;
    function runSynced(fn) {
      if (syncTimer !== null) {
        clearTimeout(syncTimer);
        syncTimer = null;
      }
      isSyncingGroups = true;
      fn();
      syncTimer = setTimeout(function() {
        isSyncingGroups = false;
        syncTimer = null;
      }, 0);
    }
    runSynced(function() {
      blocks.forEach((el) => {
        const key = el.dataset.groupKey || "";
        if (collapsed.has(key)) {
          el.open = false;
        }
      });
    });
    blocks.forEach((el) => {
      const key = el.dataset.groupKey || "";
      el.addEventListener("toggle", function() {
        if (isSyncingGroups || container.dataset.groupSearchActive === "true")
          return;
        const next = readCollapsedGroups();
        if (el.open) {
          next.delete(key);
        } else {
          next.add(key);
        }
        writeCollapsedGroups(next);
      });
    });
    const expandBtn = document.querySelector("[data-groups-expand]");
    if (expandBtn) {
      expandBtn.onclick = function() {
        const next = readCollapsedGroups();
        runSynced(function() {
          blocks.forEach((el) => {
            el.open = true;
            next.delete(el.dataset.groupKey || "");
          });
        });
        writeCollapsedGroups(next);
      };
    }
    const collapseBtn = document.querySelector("[data-groups-collapse]");
    if (collapseBtn) {
      collapseBtn.onclick = function() {
        const next = readCollapsedGroups();
        runSynced(function() {
          blocks.forEach((el) => {
            el.open = false;
            next.add(el.dataset.groupKey || "");
          });
        });
        writeCollapsedGroups(next);
      };
    }
  }
  document.addEventListener("DOMContentLoaded", initCollapsibleGroups);
  document.body.addEventListener("htmx:afterSwap", function(evt) {
    const target = evt.target;
    if (target && target.id === "investments-workspace") {
      initCollapsibleGroups();
    }
  });
})();

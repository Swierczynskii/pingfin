(() => {
  // internal/web/frontend/dashboard-allocation.ts
  var ALLOCATION_VIEW_KEY = "pingfin.allocationView";
  var ALLOCATION_MODE_KEY = "pingfin.allocationMode";
  var ALLOCATION_MODES = ["assets", "pillars", "currency", "wrapper"];
  var activeAllocationView = "treemap";
  var activeAllocationMode = "assets";
  function isAllocationMode(value) {
    return value !== null && value !== undefined && ALLOCATION_MODES.includes(value);
  }
  try {
    const savedView = window.localStorage.getItem(ALLOCATION_VIEW_KEY);
    if (savedView === "treemap" || savedView === "donut") {
      activeAllocationView = savedView;
    }
    const savedMode = window.localStorage.getItem(ALLOCATION_MODE_KEY);
    if (isAllocationMode(savedMode)) {
      activeAllocationMode = savedMode;
    }
  } catch {}
  function applyAllocationView(view) {
    const target = view === "donut" ? "donut" : "treemap";
    activeAllocationView = target;
    const tabButtons = document.querySelectorAll("[data-allocation-view]");
    tabButtons.forEach((btn) => {
      const isSelected = btn.dataset.allocationView === target;
      btn.classList.toggle("is-active", isSelected);
      btn.setAttribute("aria-selected", isSelected ? "true" : "false");
    });
    const panels = document.querySelectorAll("[data-allocation-panel]");
    panels.forEach((panel) => {
      panel.hidden = panel.dataset.allocationPanel !== target;
    });
    const legends = document.querySelectorAll("[data-allocation-legend]");
    legends.forEach((legend) => {
      legend.hidden = legend.dataset.allocationLegend !== target;
    });
    try {
      window.localStorage.setItem(ALLOCATION_VIEW_KEY, target);
    } catch {}
  }
  function applyAllocationMode(mode) {
    const target = isAllocationMode(mode) ? mode : "assets";
    activeAllocationMode = target;
    const modeButtons = document.querySelectorAll("[data-allocation-mode]");
    modeButtons.forEach((btn) => {
      const isSelected = btn.dataset.allocationMode === target;
      btn.classList.toggle("is-active", isSelected);
      btn.setAttribute("aria-selected", isSelected ? "true" : "false");
    });
    const modePanels = document.querySelectorAll("[data-allocation-mode-panel]");
    modePanels.forEach((panel) => {
      panel.hidden = panel.dataset.allocationModePanel !== target;
    });
    const isAssets = target === "assets";
    const viewButtons = document.querySelectorAll("[data-allocation-view]");
    viewButtons.forEach((btn) => {
      btn.disabled = !isAssets;
      btn.setAttribute("aria-disabled", isAssets ? "false" : "true");
      if (isAssets) {
        btn.removeAttribute("title");
      } else {
        btn.title = btn.dataset.viewDisabledTitle || "";
      }
    });
    if (isAssets) {
      applyAllocationView(activeAllocationView);
    }
    try {
      window.localStorage.setItem(ALLOCATION_MODE_KEY, target);
    } catch {}
  }
  function initAllocationView() {
    const tabButtons = document.querySelectorAll("[data-allocation-view]");
    tabButtons.forEach((btn) => {
      btn.onclick = function() {
        if (btn.disabled || activeAllocationMode !== "assets")
          return;
        applyAllocationView(btn.dataset.allocationView || "treemap");
      };
    });
    if (tabButtons.length > 0) {
      applyAllocationView(activeAllocationView);
    }
    const donutCards = document.querySelectorAll(".donut-card");
    donutCards.forEach((card) => {
      const donutCenter = card.querySelector("[data-donut-center]");
      const donutSvg = card.querySelector(".donut-svg");
      const labelEl = card.querySelector("[data-donut-center-label]");
      const valueEl = card.querySelector("[data-donut-center-value]");
      const weightEl = card.querySelector("[data-donut-center-weight]");
      if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl)
        return;
      const sliceLinks = Array.from(card.querySelectorAll("[data-donut-slice]"));
      const legendRows = Array.from(card.querySelectorAll("[data-donut-legend]"));
      function highlightSlice(sliceId, el) {
        if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl)
          return;
        donutSvg.classList.add("has-highlight");
        sliceLinks.forEach((node) => {
          node.classList.toggle("is-highlighted", node.dataset.donutSlice === sliceId);
        });
        legendRows.forEach((node) => {
          node.classList.toggle("is-highlighted", node.dataset.donutLegend === sliceId);
        });
        labelEl.textContent = el.dataset.sliceLabel || donutCenter.dataset.defaultLabel || "";
        valueEl.textContent = el.dataset.sliceValue || donutCenter.dataset.defaultValue || "";
        weightEl.textContent = el.dataset.sliceWeight || donutCenter.dataset.defaultWeight || "";
      }
      function clearHighlight() {
        if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl)
          return;
        donutSvg.classList.remove("has-highlight");
        sliceLinks.forEach((node) => node.classList.remove("is-highlighted"));
        legendRows.forEach((node) => node.classList.remove("is-highlighted"));
        labelEl.textContent = donutCenter.dataset.defaultLabel || "";
        valueEl.textContent = donutCenter.dataset.defaultValue || "";
        weightEl.textContent = donutCenter.dataset.defaultWeight || "";
      }
      sliceLinks.forEach((node) => {
        const sliceId = node.dataset.donutSlice || "";
        node.onmouseenter = function() {
          highlightSlice(sliceId, node);
        };
        node.onfocus = function() {
          highlightSlice(sliceId, node);
        };
        node.onmouseleave = clearHighlight;
        node.onblur = clearHighlight;
      });
      legendRows.forEach((node) => {
        const sliceId = node.dataset.donutLegend || "";
        node.onmouseenter = function() {
          highlightSlice(sliceId, node);
        };
        node.onfocus = function() {
          highlightSlice(sliceId, node);
        };
        node.onmouseleave = clearHighlight;
        node.onblur = clearHighlight;
      });
    });
  }
  function initAllocationMode() {
    const modeButtons = document.querySelectorAll("[data-allocation-mode]");
    modeButtons.forEach((btn) => {
      btn.onclick = function() {
        applyAllocationMode(btn.dataset.allocationMode || "assets");
      };
    });
    applyAllocationMode(activeAllocationMode);
  }
  function initDashboardAllocation() {
    initAllocationView();
    initAllocationMode();
  }
  document.addEventListener("DOMContentLoaded", initDashboardAllocation);
  document.body.addEventListener("htmx:afterSwap", function(evt) {
    const target = evt.target;
    if (target && target.id === "dashboard-content") {
      initDashboardAllocation();
    }
  });
})();

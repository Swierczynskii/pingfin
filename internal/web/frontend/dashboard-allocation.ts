const ALLOCATION_VIEW_KEY = "pingfin.allocationView";
const ALLOCATION_MODE_KEY = "pingfin.allocationMode";
const ALLOCATION_MODES = ["assets", "pillars", "currency", "wrapper"] as const;
type AllocationMode = (typeof ALLOCATION_MODES)[number];
type AllocationView = "treemap" | "donut";

let activeAllocationView: AllocationView = "treemap";
let activeAllocationMode: AllocationMode = "assets";

function isAllocationMode(value: string | null | undefined): value is AllocationMode {
  return value !== null && value !== undefined && (ALLOCATION_MODES as readonly string[]).includes(value);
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
} catch {
}

function applyAllocationView(view: string): void {
  const target: AllocationView = view === "donut" ? "donut" : "treemap";
  activeAllocationView = target;
  const tabButtons = document.querySelectorAll<HTMLElement>("[data-allocation-view]");
  tabButtons.forEach((btn) => {
    const isSelected = btn.dataset.allocationView === target;
    btn.classList.toggle("is-active", isSelected);
    btn.setAttribute("aria-selected", isSelected ? "true" : "false");
  });
  const panels = document.querySelectorAll<HTMLElement>("[data-allocation-panel]");
  panels.forEach((panel) => {
    panel.hidden = panel.dataset.allocationPanel !== target;
  });
  const legends = document.querySelectorAll<HTMLElement>("[data-allocation-legend]");
  legends.forEach((legend) => {
    legend.hidden = legend.dataset.allocationLegend !== target;
  });
  try {
    window.localStorage.setItem(ALLOCATION_VIEW_KEY, target);
  } catch {
  }
}

function applyAllocationMode(mode: string): void {
  const target: AllocationMode = isAllocationMode(mode) ? mode : "assets";
  activeAllocationMode = target;
  const modeButtons = document.querySelectorAll<HTMLElement>("[data-allocation-mode]");
  modeButtons.forEach((btn) => {
    const isSelected = btn.dataset.allocationMode === target;
    btn.classList.toggle("is-active", isSelected);
    btn.setAttribute("aria-selected", isSelected ? "true" : "false");
  });
  const modePanels = document.querySelectorAll<HTMLElement>("[data-allocation-mode-panel]");
  modePanels.forEach((panel) => {
    panel.hidden = panel.dataset.allocationModePanel !== target;
  });
  const isAssets = target === "assets";
  const viewButtons = document.querySelectorAll<HTMLButtonElement>("[data-allocation-view]");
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
  } catch {
  }
}

function initAllocationView(): void {
  const tabButtons = document.querySelectorAll<HTMLButtonElement>("[data-allocation-view]");
  tabButtons.forEach((btn) => {
    btn.onclick = function () {
      if (btn.disabled || activeAllocationMode !== "assets") return;
      applyAllocationView(btn.dataset.allocationView || "treemap");
    };
  });
  if (tabButtons.length > 0) {
    applyAllocationView(activeAllocationView);
  }

  const donutCards = document.querySelectorAll<HTMLElement>(".donut-card");
  donutCards.forEach((card) => {
    const donutCenter = card.querySelector<HTMLElement>("[data-donut-center]");
    const donutSvg = card.querySelector<Element>(".donut-svg");
    const labelEl = card.querySelector<HTMLElement>("[data-donut-center-label]");
    const valueEl = card.querySelector<HTMLElement>("[data-donut-center-value]");
    const weightEl = card.querySelector<HTMLElement>("[data-donut-center-weight]");
    if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl) return;

    const sliceLinks = Array.from(card.querySelectorAll<HTMLElement | SVGElement>("[data-donut-slice]"));
    const legendRows = Array.from(card.querySelectorAll<HTMLElement>("[data-donut-legend]"));

    function highlightSlice(sliceId: string, el: HTMLElement | SVGElement): void {
      if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl) return;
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

    function clearHighlight(): void {
      if (!donutCenter || !donutSvg || !labelEl || !valueEl || !weightEl) return;
      donutSvg.classList.remove("has-highlight");
      sliceLinks.forEach((node) => node.classList.remove("is-highlighted"));
      legendRows.forEach((node) => node.classList.remove("is-highlighted"));
      labelEl.textContent = donutCenter.dataset.defaultLabel || "";
      valueEl.textContent = donutCenter.dataset.defaultValue || "";
      weightEl.textContent = donutCenter.dataset.defaultWeight || "";
    }

    sliceLinks.forEach((node) => {
      const sliceId = node.dataset.donutSlice || "";
      node.onmouseenter = function () { highlightSlice(sliceId, node); };
      node.onfocus = function () { highlightSlice(sliceId, node); };
      node.onmouseleave = clearHighlight;
      node.onblur = clearHighlight;
    });

    legendRows.forEach((node) => {
      const sliceId = node.dataset.donutLegend || "";
      node.onmouseenter = function () { highlightSlice(sliceId, node); };
      node.onfocus = function () { highlightSlice(sliceId, node); };
      node.onmouseleave = clearHighlight;
      node.onblur = clearHighlight;
    });
  });
}

function initAllocationMode(): void {
  const modeButtons = document.querySelectorAll<HTMLElement>("[data-allocation-mode]");
  modeButtons.forEach((btn) => {
    btn.onclick = function () {
      applyAllocationMode(btn.dataset.allocationMode || "assets");
    };
  });
  applyAllocationMode(activeAllocationMode);
}

function initDashboardAllocation(): void {
  initAllocationView();
  initAllocationMode();
}

document.addEventListener("DOMContentLoaded", initDashboardAllocation);
document.body.addEventListener("htmx:afterSwap", function (evt) {
  const target = evt.target as Element | null;
  if (target && target.id === "dashboard-content") {
    initDashboardAllocation();
  }
});

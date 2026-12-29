import type { HoverOverlayHandle, HoverSeriesDef, InvPerformancePayload } from "./types/api";
import {
  benchmarkColor,
  renderTwrSeries,
  renderValueSeries,
  syncChartLegend,
  updateBenchmarkLegend,
  updateBenchmarkStatus,
  updatePeriodDelta,
  updateRangeTwrPill,
  updateSummaryVisibility,
  type InvestmentsI18n,
  type PlottedBenchmark,
} from "./investments_chart_render";

const I18N = PingFinCharts.readI18n<InvestmentsI18n>("investments-i18n");
let activeChart: LwcChartApi | null = null;
let activeOverlay: HoverOverlayHandle | null = null;
let unbindResize: (() => void) | null = null;
let activeFetchController: AbortController | null = null;
let requestSeq = 0;
let cachedPayload: InvPerformancePayload | null = null;
let activeMode = "value";
let activeRange = "ALL";
let activeBenchmarks: string[] = [];
let modeFlashTimer: ReturnType<typeof setTimeout> | null = null;
const benchmarkLabels = new Map<string, string>();

function destroyChart(): void {
  if (activeOverlay) {
    activeOverlay.hide();
    activeOverlay = null;
  }
  if (activeChart) {
    activeChart.remove();
    activeChart = null;
  }
  if (unbindResize) {
    unbindResize();
    unbindResize = null;
  }
}

function buildSeriesUrl(baseUrl: string, benchmarks: string[]): string {
  if (!Array.isArray(benchmarks) || benchmarks.length === 0) return baseUrl;
  const sep = baseUrl.indexOf("?") === -1 ? "?" : "&";
  const params = benchmarks.map((k) => "benchmark=" + encodeURIComponent(k)).join("&");
  return baseUrl + sep + params;
}

function renderChartSeries(
  container: HTMLElement,
  payload: InvPerformancePayload,
  mode: string
): void {
  destroyChart();
  container.textContent = "";
  PingFinCharts.hideHoverOverlay(container);

  const allPoints = payload && payload.series ? payload.series : [];
  const points = PingFinCharts.filterByRange(allPoints, activeRange);
  if (points.length === 0) {
    PingFinCharts.renderEmptyState(container, I18N.empty || "");
    updatePeriodDelta([], "", activeMode);
    updateRangeTwrPill(null, activeRange, I18N);
    updateBenchmarkLegend(null, [], activeMode, I18N);
    updateBenchmarkStatus([], I18N);
    syncChartLegend([]);
    updateSummaryVisibility(false);
    return;
  }

  const rebased = PingFinCharts.rebaseTwrSeries(points, activeRange === "ALL");
  updatePeriodDelta(points, payload.currency, activeMode);
  updateRangeTwrPill(rebased, activeRange, I18N);

  const tokens = PingFinCharts.readTokens();
  const chart = PingFinCharts.createChart(container, container.clientHeight || 340, tokens);
  activeChart = chart;

  const currency = payload.currency || "";
  let plottedBenchmarks: PlottedBenchmark[] = [];
  let hoverSeries: HoverSeriesDef[];

  if (mode === "twr") {
    const res = renderTwrSeries(
      chart,
      payload,
      points,
      rebased,
      activeRange,
      activeBenchmarks,
      benchmarkLabels,
      tokens,
      I18N
    );
    hoverSeries = res.hoverSeries;
    plottedBenchmarks = res.plottedBenchmarks;
  } else {
    hoverSeries = renderValueSeries(chart, points, currency, tokens, I18N);
  }

  updateBenchmarkLegend(rebased, plottedBenchmarks, activeMode, I18N);
  updateSummaryVisibility(true);
  activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, { series: hoverSeries });
  chart.timeScale().fitContent();
  unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
}

function flashTwrModeButton(): void {
  const twrBtn = document.querySelector<HTMLElement>('[data-chart-mode="twr"]');
  if (!twrBtn) return;
  twrBtn.classList.remove("is-mode-flash");
  void twrBtn.offsetWidth;
  twrBtn.classList.add("is-mode-flash");
  if (modeFlashTimer) clearTimeout(modeFlashTimer);
  modeFlashTimer = setTimeout(function () {
    twrBtn.classList.remove("is-mode-flash");
    modeFlashTimer = null;
  }, 350);
}

function syncBenchmarkControls(): void {
  const chips = Array.from(document.querySelectorAll<HTMLElement>(".benchmark-chip"));
  const isTwr = activeMode === "twr";
  const tokens = PingFinCharts.readTokens();
  const availableKeys = new Set<string>();
  chips.forEach((chip) => {
    const key = chip.dataset.benchmarkKey || "";
    if (key) {
      availableKeys.add(key);
      benchmarkLabels.set(key, chip.dataset.benchmarkLabel || (chip.textContent || "").trim());
    }
  });
  activeBenchmarks = activeBenchmarks.filter((k) => availableKeys.has(k));
  chips.forEach((chip) => {
    const key = chip.dataset.benchmarkKey || "";
    const idx = activeBenchmarks.indexOf(key);
    const isSelected = isTwr && idx !== -1;
    chip.classList.toggle("is-active", isSelected);
    chip.setAttribute("aria-pressed", isSelected ? "true" : "false");
    const swatch = chip.querySelector<HTMLElement>(".benchmark-chip-swatch");
    if (swatch) swatch.style.backgroundColor = isSelected ? benchmarkColor(idx, tokens) : "";
  });
}

function syncModeButtons(): void {
  document.querySelectorAll<HTMLElement>("[data-chart-mode]").forEach((b) => {
    const isActive = b.dataset.chartMode === activeMode;
    b.classList.toggle("is-active", isActive);
    b.setAttribute("aria-pressed", isActive ? "true" : "false");
  });
  syncBenchmarkControls();
}

function loadAndRender(
  container: HTMLElement,
  baseUrl: string,
  rangeButtons: HTMLButtonElement[]
): void {
  if (activeFetchController) {
    activeFetchController.abort();
  }
  const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
  activeFetchController = controller;
  const seq = ++requestSeq;
  const fetchOpts = controller ? { signal: controller.signal } : undefined;
  fetch(buildSeriesUrl(baseUrl, activeBenchmarks), fetchOpts)
    .then((res) => {
      if (!res.ok) throw new Error("http " + res.status);
      return res.json() as Promise<InvPerformancePayload>;
    })
    .then((payload) => {
      if (seq !== requestSeq || !container.isConnected) return;
      cachedPayload = payload;
      const allPoints = payload && payload.series ? payload.series : [];
      if (rangeButtons) {
        activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
      }
      renderChartSeries(container, payload, activeMode);
    })
    .catch((err: unknown) => {
      const errName = err && typeof err === "object" && "name" in err ? (err as { name: string }).name : "";
      if (errName === "AbortError" || seq !== requestSeq || !container.isConnected) return;
      destroyChart();
      updatePeriodDelta([], "", activeMode);
      updateRangeTwrPill(null, activeRange, I18N);
      updateBenchmarkLegend(null, [], activeMode, I18N);
      syncChartLegend([]);
      updateSummaryVisibility(false);
      PingFinCharts.hideHoverOverlay(container);
      PingFinCharts.renderEmptyState(container, I18N.error || "");
    });
}

function initPerformanceChart(): void {
  destroyChart();
  const container = document.getElementById("investments-performance-chart");
  if (!container || typeof LightweightCharts === "undefined") return;

  const seriesUrl = container.dataset.seriesUrl;
  if (!seriesUrl) return;

  const rangeButtons = Array.from(document.querySelectorAll<HTMLButtonElement>("[data-range]"));
  rangeButtons.forEach((btn) => {
    btn.onclick = function () {
      if (btn.disabled) return;
      activeRange = btn.dataset.range || "ALL";
      const allPoints = cachedPayload && cachedPayload.series ? cachedPayload.series : [];
      activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
      if (cachedPayload) renderChartSeries(container, cachedPayload, activeMode);
    };
  });

  document.querySelectorAll<HTMLElement>("[data-chart-mode]").forEach((btn) => {
    btn.onclick = function () {
      activeMode = btn.dataset.chartMode || "value";
      syncModeButtons();
      if (cachedPayload) renderChartSeries(container, cachedPayload, activeMode);
    };
  });

  syncModeButtons();

  document.querySelectorAll<HTMLElement>(".benchmark-chip").forEach((chip) => {
    chip.onclick = function () {
      const key = chip.dataset.benchmarkKey || "";
      if (!key) return;
      const idx = activeBenchmarks.indexOf(key);
      if (activeMode !== "twr") {
        activeMode = "twr";
        if (idx === -1) activeBenchmarks.push(key);
        flashTwrModeButton();
        syncModeButtons();
      } else {
        if (idx === -1) activeBenchmarks.push(key);
        else activeBenchmarks.splice(idx, 1);
        syncBenchmarkControls();
      }
      loadAndRender(container, seriesUrl, rangeButtons);
    };
  });

  loadAndRender(container, seriesUrl, rangeButtons);
}

document.addEventListener("DOMContentLoaded", initPerformanceChart);
document.body.addEventListener("htmx:beforeSwap", function (evt) {
  const target = evt.target as Element | null;
  if (!target || target.id !== "investments-workspace") return;
  if (activeFetchController) {
    activeFetchController.abort();
    activeFetchController = null;
  }
  requestSeq += 1;
  destroyChart();
});
document.body.addEventListener("htmx:afterSwap", function (evt) {
  const target = evt.target as Element | null;
  if (target && target.id === "investments-workspace") initPerformanceChart();
});

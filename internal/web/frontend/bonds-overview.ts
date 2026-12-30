import type {
  BondsCpiSeriesPoint,
  BondsPortfolioSeriesPayload,
  BondsPortfolioSeriesPoint,
  ChartTokens,
  HoverOverlayHandle,
  ValuePoint,
} from "./types/api";

type MacroMode = "CPI" | "NBP";

interface BondsOverviewI18n extends Record<string, string> {
  portfolioEmpty: string;
  netLabel: string;
  costLabel: string;
  cpiEmpty: string;
  cpiLabel: string;
  nbpEmpty: string;
  nbpLabel: string;
  sinceFirstBondDisabled: string;
  error: string;
}

const MACRO_MODE_STORAGE_KEY = "pingfin.bonds.macroMode";
const I18N = PingFinCharts.readI18n<BondsOverviewI18n>("bonds-overview-i18n");
let activePortfolioChart: LwcChartApi | null = null;
let activePortfolioOverlay: HoverOverlayHandle | null = null;
let activeMacroChart: LwcChartApi | null = null;
let activeMacroOverlay: HoverOverlayHandle | null = null;
let unbindResize: (() => void) | null = null;
let activePortfolioRange = "ALL";
let activeMacroRange = "ALL";
let activeMacroMode: MacroMode = readStoredMacroMode();

function readStoredMacroMode(): MacroMode {
  try {
    const raw = window.localStorage.getItem(MACRO_MODE_STORAGE_KEY);
    if (raw === "NBP" || raw === "CPI") {
      return raw;
    }
  } catch {
  }
  return "CPI";
}

function writeStoredMacroMode(mode: MacroMode): void {
  try {
    window.localStorage.setItem(MACRO_MODE_STORAGE_KEY, mode);
  } catch {
  }
}

function destroyCharts(): void {
  if (activePortfolioOverlay) {
    activePortfolioOverlay.hide();
    activePortfolioOverlay = null;
  }
  if (activeMacroOverlay) {
    activeMacroOverlay.hide();
    activeMacroOverlay = null;
  }
  if (activePortfolioChart) {
    activePortfolioChart.remove();
    activePortfolioChart = null;
  }
  if (activeMacroChart) {
    activeMacroChart.remove();
    activeMacroChart = null;
  }
  if (unbindResize) {
    unbindResize();
    unbindResize = null;
  }
}

function seriesMap<T extends { time: string }>(
  series: T[] | undefined,
  read: (pt: T) => number
): Map<string, number> {
  const map = new Map<string, number>();
  (series || []).forEach((pt) => {
    const val = read(pt);
    if (typeof val === "number" && Number.isFinite(val)) {
      map.set(pt.time, val);
    }
  });
  return map;
}

function renderPortfolioChart(
  container: HTMLElement,
  series: BondsPortfolioSeriesPoint[],
  tokens: ChartTokens
): LwcChartApi | null {
  container.innerHTML = "";
  PingFinCharts.hideHoverOverlay(container);
  activePortfolioOverlay = null;
  if (!series || series.length === 0) {
    container.innerHTML = '<div class="empty-state">' + (I18N.portfolioEmpty || "") + "</div>";
    return null;
  }
  const chart = PingFinCharts.createChart(container, 300, tokens);
  const netSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesIndigo,
    lineWidth: 2,
    title: I18N.netLabel || "",
    priceScaleId: "left",
  });
  netSeries.setData(series.map((pt) => ({ time: pt.time, value: pt.net_value })));
  const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesSlate,
    lineWidth: 1,
    lineStyle: 2,
    title: I18N.costLabel || "",
    priceScaleId: "left",
  });
  costSeries.setData(series.map((pt) => ({ time: pt.time, value: pt.cost_basis })));
  activePortfolioOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
    series: [
      {
        label: I18N.netLabel || "",
        color: tokens.seriesIndigo,
        privacy: true,
        values: seriesMap(series, (pt) => pt.net_value),
        format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, "PLN"),
      },
      {
        label: I18N.costLabel || "",
        color: tokens.seriesSlate,
        privacy: true,
        values: seriesMap(series, (pt) => pt.cost_basis),
        format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, "PLN"),
      },
    ],
  });
  chart.timeScale().fitContent();
  return chart;
}

function formatUnsignedPct(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "-";
  return val.toFixed(2) + "%";
}

function renderCpiChart(
  container: HTMLElement,
  cpiSeries: BondsCpiSeriesPoint[],
  tokens: ChartTokens
): LwcChartApi | null {
  container.innerHTML = "";
  PingFinCharts.hideHoverOverlay(container);
  activeMacroOverlay = null;
  if (!cpiSeries || cpiSeries.length === 0) {
    container.innerHTML = '<div class="empty-state">' + (I18N.cpiEmpty || "") + "</div>";
    return null;
  }
  const chart = PingFinCharts.createChart(container, 220, tokens);
  const cpiLine = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesOchre,
    lineWidth: 2,
    title: I18N.cpiLabel || "",
    priceScaleId: "left",
  });
  cpiLine.setData(cpiSeries.map((pt) => ({ time: pt.time, value: pt.value })));
  activeMacroOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
    series: [
      {
        label: I18N.cpiLabel || "",
        color: tokens.seriesOchre,
        privacy: false,
        values: seriesMap(cpiSeries, (pt) => pt.value),
        format: (val: number | null | undefined) => PingFinCharts.formatSignedPct(val),
      },
    ],
  });
  chart.timeScale().fitContent();
  return chart;
}

function renderNbpChart(
  container: HTMLElement,
  nbpSeries: ValuePoint[],
  tokens: ChartTokens
): LwcChartApi | null {
  container.innerHTML = "";
  PingFinCharts.hideHoverOverlay(container);
  activeMacroOverlay = null;
  if (!nbpSeries || nbpSeries.length === 0) {
    container.innerHTML = '<div class="empty-state">' + (I18N.nbpEmpty || "") + "</div>";
    return null;
  }
  const chart = PingFinCharts.createChart(container, 220, tokens);
  const nbpLine = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesIndigo,
    lineWidth: 2,
    lineType: LightweightCharts.LineType ? LightweightCharts.LineType.WithSteps : 1,
    title: I18N.nbpLabel || "",
    priceScaleId: "left",
  });
  nbpLine.setData(nbpSeries.map((pt) => ({ time: pt.time, value: pt.value })));
  activeMacroOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
    series: [
      {
        label: I18N.nbpLabel || "",
        color: tokens.seriesIndigo,
        privacy: false,
        values: seriesMap(nbpSeries, (pt) => pt.value),
        format: formatUnsignedPct,
      },
    ],
  });
  chart.timeScale().fitContent();
  return chart;
}

function cpiCutoffForRange(
  cpiSeries: BondsCpiSeriesPoint[],
  rangeKey: string,
  firstBondDate: string
): string | null {
  if (rangeKey === "SINCE_FIRST_BOND") {
    return firstBondDate ? firstBondDate.slice(0, 7) + "-01" : null;
  }
  const last = cpiSeries[cpiSeries.length - 1];
  if (!last) return null;
  return PingFinCharts.rangeCutoffIso(last.time, rangeKey);
}

function filterCpiSeriesByRange(
  cpiSeries: BondsCpiSeriesPoint[],
  rangeKey: string,
  firstBondDate: string
): BondsCpiSeriesPoint[] {
  if (!cpiSeries || cpiSeries.length === 0) return [];
  const cutoffIso = cpiCutoffForRange(cpiSeries, rangeKey, firstBondDate);
  if (!cutoffIso) return cpiSeries;
  const inside = cpiSeries.filter((pt) => pt.time >= cutoffIso);
  const before = cpiSeries.filter((pt) => pt.time < cutoffIso);
  if (inside.length < 2 && before.length > 0) {
    inside.unshift(...before.slice(-(2 - inside.length)));
  }
  return inside.length > 0 ? inside : cpiSeries.slice(-2);
}

function nbpCutoffForRange(
  nbpSeries: ValuePoint[],
  rangeKey: string,
  firstBondDate: string,
  asOf: string
): string | null {
  if (rangeKey === "ALL") return null;
  if (rangeKey === "SINCE_FIRST_BOND") {
    return firstBondDate || null;
  }
  const anchor = asOf || (nbpSeries[nbpSeries.length - 1]?.time ?? "");
  if (!anchor) return null;
  return PingFinCharts.rangeCutoffIso(anchor, rangeKey);
}

function filterNbpSeriesByRange(
  nbpSeries: ValuePoint[],
  rangeKey: string,
  firstBondDate: string,
  asOf: string
): ValuePoint[] {
  if (!nbpSeries || nbpSeries.length === 0) return [];
  const cutoffIso = nbpCutoffForRange(nbpSeries, rangeKey, firstBondDate, asOf);
  let out: ValuePoint[] = cutoffIso
    ? nbpSeries.filter((pt) => pt.time >= cutoffIso)
    : nbpSeries.slice();

  if (cutoffIso) {
    let carry: ValuePoint | null = null;
    for (let i = nbpSeries.length - 1; i >= 0; i--) {
      const pt = nbpSeries[i];
      if (pt && pt.time <= cutoffIso) {
        carry = pt;
        break;
      }
    }
    const first = out[0];
    if (carry && (!first || first.time > cutoffIso)) {
      out.unshift({ time: cutoffIso, value: carry.value });
    }
  }

  const last = out[out.length - 1];
  if (asOf && last && last.time < asOf) {
    out.push({ time: asOf, value: last.value });
  }
  return out;
}

function syncMacroModeUI(modeButtons: HTMLButtonElement[]): void {
  modeButtons.forEach((btn) => {
    const active = btn.dataset.macroMode === activeMacroMode;
    btn.classList.toggle("is-active", active);
    btn.setAttribute("aria-pressed", active ? "true" : "false");
  });
  document.querySelectorAll<HTMLElement>("[data-macro-note]").forEach((el) => {
    el.hidden = el.dataset.macroNote !== activeMacroMode;
  });
  document.querySelectorAll<HTMLElement>("[data-macro-legend]").forEach((el) => {
    el.hidden = el.dataset.macroLegend !== activeMacroMode;
  });
}

function applyMacroChart(
  macroContainer: HTMLElement | null,
  payload: BondsPortfolioSeriesPayload,
  tokens: ChartTokens
): void {
  if (!macroContainer) return;
  if (activeMacroRange === "SINCE_FIRST_BOND" && !payload.first_bond_date) {
    activeMacroRange = "ALL";
  }
  if (activeMacroOverlay) {
    activeMacroOverlay.hide();
    activeMacroOverlay = null;
  }
  if (activeMacroChart) {
    activeMacroChart.remove();
    activeMacroChart = null;
  }
  if (activeMacroMode === "NBP") {
    const series = filterNbpSeriesByRange(
      payload.nbp_rate_series || [],
      activeMacroRange,
      payload.first_bond_date || "",
      payload.as_of || ""
    );
    activeMacroChart = renderNbpChart(macroContainer, series, tokens);
    return;
  }
  const series = filterCpiSeriesByRange(
    payload.cpi_series || [],
    activeMacroRange,
    payload.first_bond_date || ""
  );
  activeMacroChart = renderCpiChart(macroContainer, series, tokens);
}

function applyPortfolioRange(
  portfolioContainer: HTMLElement | null,
  fullSeries: BondsPortfolioSeriesPoint[],
  tokens: ChartTokens
): void {
  if (!portfolioContainer) return;
  if (activePortfolioOverlay) {
    activePortfolioOverlay.hide();
    activePortfolioOverlay = null;
  }
  if (activePortfolioChart) {
    activePortfolioChart.remove();
    activePortfolioChart = null;
  }
  const filtered = PingFinCharts.filterByRange(fullSeries, activePortfolioRange);
  activePortfolioChart = renderPortfolioChart(portfolioContainer, filtered, tokens);
}

function syncMacroRangeButtons(buttons: HTMLButtonElement[], hasFirstBond: boolean): void {
  buttons.forEach((btn) => {
    const isSinceFirstBond = btn.dataset.macroRange === "SINCE_FIRST_BOND";
    if (isSinceFirstBond) {
      btn.disabled = !hasFirstBond;
      btn.setAttribute("aria-disabled", hasFirstBond ? "false" : "true");
      if (hasFirstBond) {
        btn.removeAttribute("title");
      } else {
        btn.title = I18N.sinceFirstBondDisabled || "";
      }
    }
    const active = btn.dataset.macroRange === activeMacroRange;
    btn.classList.toggle("is-active", active);
    btn.setAttribute("aria-pressed", active ? "true" : "false");
  });
}

function initBondsCharts(): void {
  const portfolioContainer = document.getElementById("bonds-portfolio-chart");
  const macroContainer = document.getElementById("bonds-macro-chart");
  if (!portfolioContainer || typeof LightweightCharts === "undefined") return;
  const seriesUrl = portfolioContainer.dataset.seriesUrl;
  if (!seriesUrl) return;
  destroyCharts();
  const tokens = PingFinCharts.readTokens();
  const modeButtons = Array.from(
    document.querySelectorAll<HTMLButtonElement>("[data-macro-mode]")
  );
  syncMacroModeUI(modeButtons);

  fetch(seriesUrl)
    .then((res) => res.json() as Promise<BondsPortfolioSeriesPayload>)
    .then((payload) => {
      const portfolioSeries = payload.series || [];
      const portfolioRangeButtons = Array.from(
        document.querySelectorAll<HTMLButtonElement>("[data-bonds-range]")
      );
      activePortfolioRange = PingFinCharts.syncRangeButtons(
        portfolioRangeButtons,
        portfolioSeries,
        activePortfolioRange
      );
      applyPortfolioRange(portfolioContainer, portfolioSeries, tokens);
      portfolioRangeButtons.forEach((btn) => {
        btn.onclick = function () {
          if (btn.disabled) return;
          activePortfolioRange = btn.dataset.range || "ALL";
          activePortfolioRange = PingFinCharts.syncRangeButtons(
            portfolioRangeButtons,
            portfolioSeries,
            activePortfolioRange
          );
          applyPortfolioRange(portfolioContainer, portfolioSeries, tokens);
        };
      });

      const hasFirstBond = Boolean(payload.first_bond_date);
      const macroRangeButtons = Array.from(
        document.querySelectorAll<HTMLButtonElement>("[data-macro-range]")
      );
      applyMacroChart(macroContainer, payload, tokens);
      syncMacroRangeButtons(macroRangeButtons, hasFirstBond);
      macroRangeButtons.forEach((btn) => {
        btn.onclick = function () {
          if (btn.disabled) return;
          activeMacroRange = btn.dataset.macroRange || "ALL";
          syncMacroRangeButtons(macroRangeButtons, hasFirstBond);
          applyMacroChart(macroContainer, payload, tokens);
        };
      });
      modeButtons.forEach((btn) => {
        btn.onclick = function () {
          const next = btn.dataset.macroMode;
          if (next !== "CPI" && next !== "NBP") return;
          activeMacroMode = next;
          writeStoredMacroMode(activeMacroMode);
          syncMacroModeUI(modeButtons);
          applyMacroChart(macroContainer, payload, tokens);
        };
      });

      unbindResize = PingFinCharts.bindResize(() => [
        { chart: activePortfolioChart, container: portfolioContainer },
        { chart: activeMacroChart, container: macroContainer },
      ]);
    })
    .catch(() => {
      destroyCharts();
      PingFinCharts.hideHoverOverlay(portfolioContainer);
      portfolioContainer.innerHTML = '<div class="empty-state">' + (I18N.error || "") + "</div>";
      if (macroContainer) {
        PingFinCharts.hideHoverOverlay(macroContainer);
        macroContainer.innerHTML = '<div class="empty-state">' + (I18N.error || "") + "</div>";
      }
    });
}

document.addEventListener("DOMContentLoaded", initBondsCharts);
document.body.addEventListener("htmx:afterSwap", function (evt) {
  const target = evt.target as Element | null;
  if (target && target.id === "bonds-overview-content") {
    initBondsCharts();
  }
});

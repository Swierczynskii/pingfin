import type {
  DashHistoryPayload,
  DashHistoryPoint,
  HoverOverlayHandle,
  HoverSeriesDef,
  ValuePoint,
} from "./types/api";

interface DashboardI18n extends Record<string, string> {
  empty: string;
  error: string;
  investments: string;
  bonds: string;
  cash: string;
  netWorth: string;
  costBasis: string;
  realCostBasis: string;
  cpiPillarsDisabled: string;
}

const I18N = PingFinCharts.readI18n<DashboardI18n>("dashboard-i18n");
let activeChart: LwcChartApi | null = null;
let activeOverlay: HoverOverlayHandle | null = null;
let unbindResize: (() => void) | null = null;
let cachedPayload: DashHistoryPayload | null = null;
let activeRange = "ALL";
let activeMode = "total";
let showInflation = false;
let savedShowInflation: boolean | null = null;

function hideActiveOverlay(): void {
  if (activeOverlay) {
    activeOverlay.hide();
    activeOverlay = null;
  }
}

function syncInflationToggleForMode(): void {
  const inflationBtn = document.querySelector<HTMLButtonElement>("[data-inflation-toggle]");
  const cpiNote = document.getElementById("dashboard-cpi-note");
  if (activeMode === "pillars") {
    if (savedShowInflation === null) {
      savedShowInflation = showInflation;
    }
    showInflation = false;
    if (inflationBtn) {
      inflationBtn.disabled = true;
      inflationBtn.setAttribute("aria-disabled", "true");
      inflationBtn.setAttribute("aria-pressed", "false");
      inflationBtn.classList.remove("is-active");
      inflationBtn.title =
        inflationBtn.dataset.cpiDisabledTitle || I18N.cpiPillarsDisabled || "";
    }
    if (cpiNote) {
      cpiNote.style.display = "none";
    }
  } else {
    if (savedShowInflation !== null) {
      showInflation = savedShowInflation;
      savedShowInflation = null;
    }
    if (inflationBtn) {
      inflationBtn.disabled = false;
      inflationBtn.setAttribute("aria-disabled", "false");
      inflationBtn.removeAttribute("title");
      inflationBtn.classList.toggle("is-active", showInflation);
      inflationBtn.setAttribute("aria-pressed", showInflation ? "true" : "false");
    }
  }
}

function lookupCpiBps(
  cpiMonthly: Record<string, number>,
  sortedMonths: string[],
  isoDate: string
): number | null {
  if (!sortedMonths || sortedMonths.length === 0) return null;
  const ym = isoDate.slice(0, 7);
  if (Object.prototype.hasOwnProperty.call(cpiMonthly, ym)) {
    return cpiMonthly[ym] ?? null;
  }
  let chosen = sortedMonths[0] ?? "";
  for (let i = 0; i < sortedMonths.length; i++) {
    const m = sortedMonths[i];
    if (m !== undefined && m <= ym) {
      chosen = m;
    } else {
      break;
    }
  }
  return cpiMonthly[chosen] ?? null;
}

function pointCostBasis(pt: DashHistoryPoint): number {
  return typeof pt.cost_basis === "number" ? pt.cost_basis : pt.total;
}

function computeInflationAdjustedCostBasisSeries(
  points: DashHistoryPoint[],
  cpiMonthly?: Record<string, number> | null
): ValuePoint[] | null {
  const cpi = cpiMonthly || {};
  const sortedMonths = Object.keys(cpi).sort();
  const firstPt = points[0];
  if (sortedMonths.length === 0 || !firstPt) {
    return null;
  }
  const out: ValuePoint[] = [];
  let prevCostBasis = pointCostBasis(firstPt);
  let realCost = prevCostBasis;
  let prevMs = Date.parse(firstPt.time + "T00:00:00Z");
  for (let i = 0; i < points.length; i++) {
    const pt = points[i];
    if (!pt) continue;
    const curMs = Date.parse(pt.time + "T00:00:00Z");
    const curCostBasis = pointCostBasis(pt);
    if (i > 0) {
      const dtDays = Math.max(0, (curMs - prevMs) / 86400000);
      const yoyBps = lookupCpiBps(cpi, sortedMonths, pt.time);
      if (yoyBps !== null && dtDays > 0) {
        const annualRate = yoyBps / 10000.0;
        if (1 + annualRate > 0) {
          realCost *= Math.pow(1 + annualRate, dtDays / 365.25);
        }
      }
      const deltaCost = curCostBasis - prevCostBasis;
      realCost = Math.max(0, realCost + deltaCost);
    }
    prevCostBasis = curCostBasis;
    prevMs = curMs;
    out.push({
      time: pt.time,
      value: Math.round(realCost * 100) / 100,
    });
  }
  return out;
}

function updatePeriodSummary(points: DashHistoryPoint[], currency: string, rangeKey: string): void {
  const wrap = document.getElementById("dashboard-period-summary");
  const deltaEl = document.getElementById("dashboard-period-delta");
  const deltaPctEl = document.getElementById("dashboard-period-delta-pct");
  const twrEl = document.getElementById("dashboard-period-twr");
  if (!wrap || !deltaEl || !deltaPctEl || !twrEl) return;

  const startPt = points[0];
  const endPt = points[points.length - 1];
  if (!startPt || !endPt) {
    wrap.hidden = true;
    return;
  }

  const deltaAmt = endPt.total - startPt.total;
  const deltaPct = startPt.total > 0 ? (deltaAmt / startPt.total) * 100 : null;
  const amtCls = PingFinCharts.deltaClass(deltaAmt);

  deltaEl.textContent = PingFinCharts.formatSignedCurrency(deltaAmt, currency);
  deltaEl.className = "mono privacy-mask" + (amtCls ? " " + amtCls : "");

  if (deltaPct !== null && Number.isFinite(deltaPct)) {
    deltaPctEl.textContent = "(" + PingFinCharts.formatSignedPct(deltaPct) + ")";
    deltaPctEl.className = "mono" + (amtCls ? " " + amtCls : "");
  } else {
    deltaPctEl.textContent = "";
    deltaPctEl.className = "mono";
  }

  const rebased = PingFinCharts.rebaseTwrSeries(points, rangeKey === "ALL");
  const twrCls = PingFinCharts.deltaClass(rebased.windowTwr);
  twrEl.textContent = PingFinCharts.formatSignedPct(rebased.windowTwr);
  twrEl.className = "chart-return-pill mono" + (twrCls ? " " + twrCls : "");

  wrap.hidden = false;
}

function syncChartLegend(visibleKeys: string[]): void {
  const visible = new Set(visibleKeys || []);
  document.querySelectorAll<HTMLElement>("[data-legend-series]").forEach((item) => {
    item.hidden = !visible.has(item.dataset.legendSeries || "");
  });
}

function mapValues<T extends { time: string }>(
  points: T[],
  read: (pt: T) => number | undefined
): Map<string, number> {
  const map = new Map<string, number>();
  points.forEach((pt) => {
    const val = read(pt);
    if (typeof val === "number" && Number.isFinite(val)) {
      map.set(pt.time, val);
    }
  });
  return map;
}

function renderHistoryChart(container: HTMLElement, payload: DashHistoryPayload): void {
  if (activeChart) {
    activeChart.remove();
    activeChart = null;
  }
  hideActiveOverlay();
  if (unbindResize) {
    unbindResize();
    unbindResize = null;
  }
  container.innerHTML = "";
  PingFinCharts.hideHoverOverlay(container);

  const allPoints = payload && payload.series ? payload.series : [];
  const points = PingFinCharts.filterByRange(allPoints, activeRange);
  updatePeriodSummary(points, payload ? payload.currency : "", activeRange);
  if (points.length === 0) {
    container.innerHTML =
      '<div class="empty-state" style="border:0;height:100%;display:flex;flex-direction:column;justify-content:center;">' +
      (I18N.empty || "") +
      "</div>";
    syncChartLegend([]);
    return;
  }

  const tokens = PingFinCharts.readTokens();
  const seriesIndigo = tokens.seriesIndigo;
  const chart = PingFinCharts.createChart(container, container.clientHeight || 300, tokens);
  activeChart = chart;

  const cpiNote = document.getElementById("dashboard-cpi-note");
  if (cpiNote) {
    cpiNote.style.display = "none";
  }

  const currency = payload.currency || "";
  const renderedSeries: string[] = [];
  const hoverSeries: Array<HoverSeriesDef<number>> = [];
  if (activeMode === "pillars") {
    renderedSeries.push("investments", "bonds", "cash");
    const invSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: seriesIndigo,
      lineWidth: 2,
      title: I18N.investments || "",
      priceScaleId: "left",
    });
    invSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.investments })));

    const bondSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesPlum,
      lineWidth: 2,
      title: I18N.bonds || "",
      priceScaleId: "left",
    });
    bondSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.bonds })));

    const cashSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesOchre,
      lineWidth: 2,
      title: I18N.cash || "",
      priceScaleId: "left",
    });
    cashSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.cash })));

    hoverSeries.push(
      {
        label: I18N.investments || "",
        color: seriesIndigo,
        privacy: true,
        values: mapValues(points, (pt) => pt.investments),
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
      },
      {
        label: I18N.bonds || "",
        color: tokens.seriesPlum,
        privacy: true,
        values: mapValues(points, (pt) => pt.bonds),
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
      },
      {
        label: I18N.cash || "",
        color: tokens.seriesOchre,
        privacy: true,
        values: mapValues(points, (pt) => pt.cash),
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
      }
    );
  } else {
    renderedSeries.push("total");
    const totalSeries = chart.addSeries(LightweightCharts.AreaSeries, {
      lineColor: seriesIndigo,
      topColor: "rgba(46, 64, 87, 0.14)",
      bottomColor: "rgba(46, 64, 87, 0.01)",
      lineWidth: 2,
      title: (I18N.netWorth || "") + " (" + currency + ")",
      priceScaleId: "left",
    });
    totalSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.total })));
    hoverSeries.push({
      label: (I18N.netWorth || "") + " (" + currency + ")",
      color: seriesIndigo,
      privacy: true,
      values: mapValues(points, (pt) => pt.total),
      format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
    });

    if (points.some((pt) => typeof pt.cost_basis === "number")) {
      renderedSeries.push("cost");
      const costTitle = (I18N.costBasis || "").replace("__CCY__", currency);
      const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: tokens.seriesSlate,
        lineWidth: 1,
        lineStyle: 2,
        title: costTitle,
        priceScaleId: "left",
      });
      costSeries.setData(
        points.map((pt) => ({ time: pt.time, value: pointCostBasis(pt) }))
      );
      hoverSeries.push({
        label: costTitle,
        color: tokens.seriesSlate,
        privacy: true,
        values: mapValues(points, (pt) => pt.cost_basis),
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
      });
    }

    if (showInflation && activeMode !== "pillars") {
      const fullRealData = computeInflationAdjustedCostBasisSeries(
        allPoints,
        payload.cpi_monthly
      );
      const realData = fullRealData ? PingFinCharts.filterByRange(fullRealData, activeRange) : null;
      if (realData && realData.length > 0) {
        renderedSeries.push("real");
        const realTitle = (I18N.realCostBasis || "").replace("__CCY__", currency);
        const realSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: tokens.loss,
          lineWidth: 2,
          lineStyle: 1,
          title: realTitle,
          priceScaleId: "left",
        });
        realSeries.setData(realData);
        hoverSeries.push({
          label: realTitle,
          color: tokens.loss,
          privacy: true,
          values: mapValues(realData, (pt) => pt.value),
          format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
        });
      } else if (cpiNote) {
        cpiNote.style.display = "block";
      }
    }
  }

  syncChartLegend(renderedSeries);
  activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, { series: hoverSeries });
  chart.timeScale().fitContent();
  unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
}

function initDashboardChart(): void {
  const container = document.getElementById("dashboard-history-chart");
  if (!container || typeof LightweightCharts === "undefined") return;

  const historyUrl = container.dataset.historyUrl;
  if (!historyUrl) return;

  const rangeButtons = Array.from(document.querySelectorAll<HTMLButtonElement>("[data-range]"));
  rangeButtons.forEach((btn) => {
    btn.onclick = function () {
      if (btn.disabled) return;
      activeRange = btn.dataset.range || "ALL";
      const allPoints = cachedPayload && cachedPayload.series ? cachedPayload.series : [];
      activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
      if (cachedPayload) {
        renderHistoryChart(container, cachedPayload);
      }
    };
  });

  const modeButtons = document.querySelectorAll<HTMLButtonElement>("[data-series-mode]");
  modeButtons.forEach((btn) => {
    btn.classList.toggle("is-active", btn.dataset.seriesMode === activeMode);
    btn.onclick = function () {
      activeMode = btn.dataset.seriesMode || "total";
      modeButtons.forEach((b) =>
        b.classList.toggle("is-active", b.dataset.seriesMode === activeMode)
      );
      syncInflationToggleForMode();
      if (cachedPayload) {
        renderHistoryChart(container, cachedPayload);
      }
    };
  });

  syncInflationToggleForMode();

  const inflationBtn = document.querySelector<HTMLButtonElement>("[data-inflation-toggle]");
  if (inflationBtn) {
    inflationBtn.onclick = function () {
      if (
        inflationBtn.disabled ||
        inflationBtn.getAttribute("aria-disabled") === "true" ||
        activeMode === "pillars"
      ) {
        return;
      }
      showInflation = !showInflation;
      inflationBtn.classList.toggle("is-active", showInflation);
      inflationBtn.setAttribute("aria-pressed", showInflation ? "true" : "false");
      if (cachedPayload) {
        renderHistoryChart(container, cachedPayload);
      }
    };
  }

  fetch(historyUrl)
    .then((res) => res.json() as Promise<DashHistoryPayload>)
    .then((payload) => {
      cachedPayload = payload;
      const allPoints = payload && payload.series ? payload.series : [];
      activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
      renderHistoryChart(container, payload);
    })
    .catch(() => {
      container.innerHTML = '<div class="empty-state">' + (I18N.error || "") + "</div>";
      syncChartLegend([]);
      updatePeriodSummary([], "", activeRange);
    });
}

document.addEventListener("DOMContentLoaded", initDashboardChart);
document.body.addEventListener("htmx:afterSwap", function (evt) {
  const target = evt.target as Element | null;
  if (target && target.id === "dashboard-content") {
    initDashboardChart();
  }
});

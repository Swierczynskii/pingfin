import type {
  HoverOverlayHandle,
  HoverSeriesDef,
  InvPositionChartPayload,
  InvPositionMarker,
  ValuePoint,
} from "./types/api";

interface PositionChartI18n extends Record<string, string> {
  empty: string;
  error: string;
  priceLabel: string;
  avgCost: string;
  buy: string;
  sell: string;
  vsAvg: string;
}

interface PositionRangeView {
  prices: ValuePoint[];
  minTime: string;
  maxTime: string;
  markers: InvPositionMarker[];
}

const I18N = PingFinCharts.readI18n<PositionChartI18n>("position-chart-i18n");
let activeChart: LwcChartApi | null = null;
let activeOverlay: HoverOverlayHandle | null = null;
let unbindResize: (() => void) | null = null;
let cachedPayload: InvPositionChartPayload | null = null;
let activeRange = "ALL";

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

function setAvgCostLegendVisible(visible: boolean): void {
  const legend = document.getElementById("position-avg-cost-legend");
  if (legend) {
    legend.hidden = !visible;
  }
}

function filterMarkersByWindow(
  markers: InvPositionMarker[] | undefined,
  minTime: string,
  maxTime: string
): InvPositionMarker[] {
  if (!Array.isArray(markers) || markers.length === 0) return [];
  return markers
    .filter((m) => m.time >= minTime && m.time <= maxTime)
    .sort((a, b) => (a.time < b.time ? -1 : a.time > b.time ? 1 : 0));
}

function buildRangeView(payload: InvPositionChartPayload, rangeKey: string): PositionRangeView {
  const allPrices = payload && Array.isArray(payload.prices) ? payload.prices : [];
  const prices = PingFinCharts.filterByRange(allPrices, rangeKey);
  const first = prices[0];
  const last = prices[prices.length - 1];
  if (!first || !last) {
    return { prices: [], minTime: "", maxTime: "", markers: [] };
  }
  const minTime = first.time;
  const maxTime = last.time;
  return {
    prices,
    minTime,
    maxTime,
    markers: filterMarkersByWindow(payload.markers, minTime, maxTime),
  };
}

function renderPriceChart(
  container: HTMLElement,
  payload: InvPositionChartPayload,
  rangeKey: string
): void {
  destroyChart();
  PingFinCharts.hideHoverOverlay(container);
  container.textContent = "";

  const view = buildRangeView(payload, rangeKey);
  const visiblePrices = view.prices;
  if (visiblePrices.length === 0) {
    setAvgCostLegendVisible(false);
    PingFinCharts.renderEmptyState(container, I18N.empty || "");
    return;
  }

  const tokens = PingFinCharts.readTokens();
  const chart = PingFinCharts.createChart(container, container.clientHeight || 340, tokens);
  activeChart = chart;

  const currency = payload.currency || "";
  const priceSeries = chart.addSeries(LightweightCharts.AreaSeries, {
    lineColor: tokens.seriesIndigo,
    topColor: "rgba(46, 64, 87, 0.16)",
    bottomColor: "rgba(46, 64, 87, 0.01)",
    lineWidth: 2,
    title: (I18N.priceLabel || "").replace("__CCY__", currency),
    priceFormat: {
      type: "custom",
      formatter: PingFinCharts.formatAxisNumber,
    },
    priceScaleId: "left",
  });
  priceSeries.setData(visiblePrices.map((pt) => ({ time: pt.time, value: pt.value })));

  const avgCost = payload.avg_cost;
  const hasAvgCost = typeof avgCost === "number" && Number.isFinite(avgCost) && avgCost > 0;
  setAvgCostLegendVisible(hasAvgCost);
  if (hasAvgCost) {
    priceSeries.createPriceLine({
      price: avgCost,
      color: tokens.seriesOchre,
      lineWidth: 2,
      lineStyle: LightweightCharts.LineStyle.Dashed,
      axisLabelVisible: true,
      title: I18N.avgCost || "",
    });
  }

  if (view.markers.length > 0) {
    const chartMarkers: LwcSeriesMarker[] = view.markers.map((m) => {
      const isBuy = m.type === "BUY";
      return {
        time: m.time,
        position: isBuy ? "belowBar" : "aboveBar",
        color: isBuy ? tokens.seriesCeladon : tokens.loss,
        shape: isBuy ? "arrowUp" : "arrowDown",
        text: (isBuy ? I18N.buy || "" : I18N.sell || "") + " " + m.quantity,
      };
    });
    if (typeof LightweightCharts.createSeriesMarkers === "function") {
      LightweightCharts.createSeriesMarkers(priceSeries, chartMarkers);
    }
  }

  const priceByTime = new Map<string, number>();
  visiblePrices.forEach((pt) => priceByTime.set(pt.time, pt.value));
  const hoverSeries: Array<HoverSeriesDef<number>> = [
    {
      label: (I18N.priceLabel || "").replace("__CCY__", currency),
      color: tokens.seriesIndigo,
      privacy: true,
      values: priceByTime,
      format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
    },
  ];
  if (hasAvgCost) {
    hoverSeries.push({
      label: I18N.vsAvg || "",
      color: null,
      privacy: false,
      valueAt: (timeKey) => {
        const price = priceByTime.get(timeKey);
        if (typeof price !== "number" || !Number.isFinite(price)) return null;
        return ((price - avgCost) / avgCost) * 100;
      },
      format: (val) => PingFinCharts.formatSignedPct(val),
      valueClass: (val) => PingFinCharts.deltaClass(val),
    });
  }

  activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, { series: hoverSeries });
  chart.timeScale().fitContent();
  unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
}

function applyRange(
  container: HTMLElement,
  rangeButtons: HTMLButtonElement[],
  nextRange: string
): void {
  const allPrices = cachedPayload && Array.isArray(cachedPayload.prices) ? cachedPayload.prices : [];
  activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPrices, nextRange);
  if (cachedPayload) {
    renderPriceChart(container, cachedPayload, activeRange);
  }
}

function initPositionPriceChart(): void {
  const container = document.getElementById("position-price-chart");
  if (!container || typeof LightweightCharts === "undefined") return;

  const chartUrl = container.dataset.chartUrl;
  if (!chartUrl) return;

  const rangeButtons = Array.from(
    document.querySelectorAll<HTMLButtonElement>("[data-price-range]")
  );
  rangeButtons.forEach((btn) => {
    btn.onclick = function () {
      if (btn.disabled || btn.getAttribute("aria-disabled") === "true" || !cachedPayload) return;
      applyRange(container, rangeButtons, btn.dataset.range || btn.dataset.priceRange || "ALL");
    };
  });

  fetch(chartUrl)
    .then((res) => {
      if (!res.ok) throw new Error("http " + res.status);
      return res.json() as Promise<InvPositionChartPayload>;
    })
    .then((payload) => {
      cachedPayload = payload;
      applyRange(container, rangeButtons, activeRange);
    })
    .catch(() => {
      cachedPayload = null;
      destroyChart();
      PingFinCharts.syncRangeButtons(rangeButtons, [], activeRange);
      PingFinCharts.hideHoverOverlay(container);
      setAvgCostLegendVisible(false);
      PingFinCharts.renderEmptyState(container, I18N.error || "");
    });
}

document.addEventListener("DOMContentLoaded", initPositionPriceChart);

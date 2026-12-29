import type {
  BondsLotSeriesPayload,
  ChartTokens,
  HoverOverlayHandle,
  ValuePoint,
} from "./types/api";

interface BondDetailI18n extends Record<string, string> {
  empty: string;
  error: string;
  net: string;
  gross: string;
  cost: string;
}

const I18N = PingFinCharts.readI18n<BondDetailI18n>("bond-detail-i18n");
let activeChart: LwcChartApi | null = null;
let activeOverlay: HoverOverlayHandle | null = null;
let unbindResize: (() => void) | null = null;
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

function pointMap(points: ValuePoint[] | undefined): Map<string, number> {
  const map = new Map<string, number>();
  (points || []).forEach((pt) => {
    if (pt && typeof pt.value === "number" && Number.isFinite(pt.value)) {
      map.set(pt.time, pt.value);
    }
  });
  return map;
}

function renderBondChart(
  container: HTMLElement,
  data: BondsLotSeriesPayload,
  tokens: ChartTokens
): void {
  destroyChart();
  container.innerHTML = "";
  PingFinCharts.hideHoverOverlay(container);
  const netPoints = PingFinCharts.filterByRange(data.net_value || [], activeRange);
  const grossPoints = PingFinCharts.filterByRange(data.gross_value || [], activeRange);
  const costPoints = PingFinCharts.filterByRange(data.cost_basis || [], activeRange);
  if (!netPoints || netPoints.length === 0) {
    container.innerHTML = '<div class="empty-state">' + (I18N.empty || "") + "</div>";
    return;
  }
  const chart = PingFinCharts.createChart(container, 300, tokens);

  const netSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesCeladon,
    lineWidth: 2,
    title: I18N.net || "",
    priceScaleId: "left",
  });
  netSeries.setData(netPoints);

  const grossSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesIndigo,
    lineWidth: 1,
    lineStyle: 2,
    title: I18N.gross || "",
    priceScaleId: "left",
  });
  grossSeries.setData(grossPoints);

  const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesSlate,
    lineWidth: 1,
    lineStyle: 1,
    title: I18N.cost || "",
    priceScaleId: "left",
  });
  costSeries.setData(costPoints);

  activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
    series: [
      {
        label: I18N.net || "",
        color: tokens.seriesCeladon,
        privacy: true,
        values: pointMap(netPoints),
        format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, "PLN"),
      },
      {
        label: I18N.gross || "",
        color: tokens.seriesIndigo,
        privacy: true,
        values: pointMap(grossPoints),
        format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, "PLN"),
      },
      {
        label: I18N.cost || "",
        color: tokens.seriesSlate,
        privacy: true,
        values: pointMap(costPoints),
        format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, "PLN"),
      },
    ],
  });

  chart.timeScale().fitContent();
  activeChart = chart;
  unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
}

function initBondChart(): void {
  const container = document.getElementById("bond-value-chart");
  if (!container || typeof LightweightCharts === "undefined") return;

  const seriesUrl = container.dataset.seriesUrl;
  if (!seriesUrl) return;
  const tokens = PingFinCharts.readTokens();
  fetch(seriesUrl)
    .then((res) => res.json() as Promise<BondsLotSeriesPayload>)
    .then((data) => {
      const rangeButtons = Array.from(
        document.querySelectorAll<HTMLButtonElement>("[data-bond-detail-range]")
      );
      activeRange = PingFinCharts.syncRangeButtons(rangeButtons, data.net_value || [], activeRange);
      renderBondChart(container, data, tokens);
      rangeButtons.forEach((btn) => {
        btn.onclick = function () {
          if (btn.disabled) return;
          activeRange = btn.dataset.range || "ALL";
          activeRange = PingFinCharts.syncRangeButtons(
            rangeButtons,
            data.net_value || [],
            activeRange
          );
          renderBondChart(container, data, tokens);
        };
      });
    })
    .catch(() => {
      destroyChart();
      PingFinCharts.hideHoverOverlay(container);
      container.innerHTML = '<div class="empty-state">' + (I18N.error || "") + "</div>";
    });
}

document.addEventListener("DOMContentLoaded", initBondChart);
document.body.addEventListener("htmx:afterSwap", function (evt) {
  const target = evt.target as Element | null;
  if (target && target.id === "bond-detail-content") {
    initBondChart();
  }
});

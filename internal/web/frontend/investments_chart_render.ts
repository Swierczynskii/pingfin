import type {
  ChartTokens,
  HoverPart,
  HoverSeriesDef,
  InvBenchmarkSeries,
  InvPerformancePayload,
  InvPerformancePoint,
  RebasedTwrResult,
} from "./types/api";

export interface InvestmentsI18n extends Record<string, string> {
  empty: string;
  error: string;
  rangeAll: string;
  twrPill: string;
  portfolioTwrLabel: string;
  spreadShort: string;
  benchmarkNoData: string;
  benchmarkLabel: string;
  twrLabel: string;
  valueLabel: string;
  costLabel: string;
  valueShort: string;
  costShort: string;
  plShort: string;
}

export interface PlottedBenchmark {
  key: string;
  label: string;
  color: string;
  rebased: RebasedTwrResult;
  byTime: Map<string, number>;
}

export function benchmarkColor(idx: number, tokens: ChartTokens): string {
  const palette = [
    tokens.seriesOchre,
    tokens.seriesIndigo,
    tokens.seriesTerracotta,
    tokens.seriesPlum,
    tokens.seriesSlate,
    tokens.seriesIndigo4,
    tokens.seriesOchre3,
    tokens.seriesPlum3,
  ];
  return palette[idx % palette.length] ?? tokens.seriesOchre;
}

export function syncChartLegend(visibleKeys: string[]): void {
  const visible = new Set(visibleKeys || []);
  document.querySelectorAll<HTMLElement>("[data-legend-series]").forEach((item) => {
    item.hidden = !visible.has(item.dataset.legendSeries || "");
  });
}

export function updatePeriodDelta(
  points: InvPerformancePoint[],
  currency: string,
  activeMode: string
): void {
  const item = document.getElementById("investments-period-delta-item");
  const deltaEl = document.getElementById("investments-period-delta");
  const deltaPctEl = document.getElementById("investments-period-delta-pct");
  if (!item || !deltaEl || !deltaPctEl) return;
  const startPt = points[0];
  const endPt = points[points.length - 1];
  if (activeMode !== "value" || !startPt || !endPt || points.length < 2) {
    item.hidden = true;
    return;
  }
  const deltaAmt = endPt.value - startPt.value;
  const deltaPct = startPt.value > 0 ? (deltaAmt / startPt.value) * 100 : null;
  const cls = PingFinCharts.deltaClass(deltaAmt);
  deltaEl.textContent = PingFinCharts.formatSignedCurrency(deltaAmt, currency);
  deltaEl.className = "mono privacy-mask" + (cls ? " " + cls : "");
  if (deltaPct !== null && Number.isFinite(deltaPct)) {
    deltaPctEl.textContent = "(" + PingFinCharts.formatSignedPct(deltaPct) + ")";
    deltaPctEl.className = "mono" + (cls ? " " + cls : "");
  } else {
    deltaPctEl.textContent = "";
    deltaPctEl.className = "mono";
  }
  item.hidden = false;
}

export function updateRangeTwrPill(
  rebased: RebasedTwrResult | null,
  rangeKey: string,
  i18n: Partial<InvestmentsI18n>
): void {
  const pill = document.getElementById("investments-range-twr-pill");
  if (!pill) return;
  if (!rebased || rebased.windowTwr === null) {
    pill.hidden = true;
    pill.textContent = "";
    pill.className = "chart-return-pill mono";
    return;
  }
  const rangeLabel = rangeKey === "ALL" ? i18n.rangeAll || "ALL" : rangeKey;
  const prefix = (i18n.twrPill || "").replace("__RANGE__", rangeLabel);
  const cls = PingFinCharts.deltaClass(rebased.windowTwr);
  pill.textContent = prefix + ": " + PingFinCharts.formatSignedPct(rebased.windowTwr);
  pill.className = "chart-return-pill mono" + (cls ? " " + cls : "");
  pill.hidden = false;
}

export function updateBenchmarkLegend(
  rebasedTwr: RebasedTwrResult | null,
  plottedBenchmarks: PlottedBenchmark[],
  activeMode: string,
  i18n: Partial<InvestmentsI18n>
): void {
  const legendContainer = document.getElementById("benchmark-legend-items");
  const readout = document.getElementById("benchmark-readout");
  const items = activeMode === "twr" && Array.isArray(plottedBenchmarks) ? plottedBenchmarks : [];

  if (legendContainer) {
    legendContainer.textContent = "";
    for (const item of items) {
      const el = document.createElement("span");
      el.className = "legend-item legend-item--benchmark";
      const swatch = document.createElement("span");
      swatch.className = "legend-swatch";
      swatch.style.backgroundColor = item.color;
      const label = document.createElement("span");
      label.textContent = item.label;
      el.appendChild(swatch);
      el.appendChild(label);
      legendContainer.appendChild(el);
    }
  }

  if (readout) {
    if (items.length === 0 || !rebasedTwr || rebasedTwr.windowTwr === null) {
      readout.hidden = true;
      readout.textContent = "";
      return;
    }
    const parts = [
      (i18n.portfolioTwrLabel || "") + ": " + PingFinCharts.formatSignedPct(rebasedTwr.windowTwr),
    ];
    for (const item of items) {
      if (item.rebased && item.rebased.windowTwr !== null) {
        parts.push(item.label + ": " + PingFinCharts.formatSignedPct(item.rebased.windowTwr));
      }
    }
    const firstItem = items[0];
    if (items.length === 1 && firstItem && firstItem.rebased && firstItem.rebased.windowTwr !== null) {
      const spread = rebasedTwr.windowTwr - firstItem.rebased.windowTwr;
      parts.push((i18n.spreadShort || "") + ": " + PingFinCharts.formatSignedPct(spread));
    }
    readout.textContent = parts.join(" · ");
    readout.hidden = false;
  }
}

export function updateBenchmarkStatus(
  noDataBenchmarks: Array<{ key: string; label?: string }>,
  i18n: Partial<InvestmentsI18n>
): void {
  const el = document.getElementById("benchmark-chart-status");
  if (!el || !noDataBenchmarks || !noDataBenchmarks.length) {
    if (el) {
      el.hidden = true;
      el.textContent = "";
    }
    return;
  }
  el.hidden = false;
  el.textContent = noDataBenchmarks
    .map((b) =>
      (i18n.benchmarkNoData || "Benchmark __LABEL__: no data available yet.").replace(
        "__LABEL__",
        b.label || b.key
      )
    )
    .join(" ");
}

export function updateSummaryVisibility(hasData: boolean): void {
  const summary = document.getElementById("investments-chart-summary");
  const defaultRow = document.getElementById("investments-period-default");
  if (!summary) return;
  summary.hidden = !hasData;
  if (defaultRow) defaultRow.hidden = false;
}

export function extractPayloadBenchmarks(payload: InvPerformancePayload | null): InvBenchmarkSeries[] {
  if (payload && Array.isArray(payload.benchmarks)) {
    return payload.benchmarks;
  }
  if (payload && payload.benchmark && Array.isArray(payload.benchmark_series)) {
    return [{ key: payload.benchmark, label: payload.benchmark, points: payload.benchmark_series }];
  }
  return [];
}

export function renderTwrSeries(
  chart: LwcChartApi,
  payload: InvPerformancePayload,
  points: InvPerformancePoint[],
  rebased: RebasedTwrResult,
  activeRange: string,
  activeBenchmarks: string[],
  benchmarkLabels: Map<string, string>,
  tokens: ChartTokens,
  i18n: Partial<InvestmentsI18n>
): { hoverSeries: HoverSeriesDef[]; plottedBenchmarks: PlottedBenchmark[] } {
  syncChartLegend(["twr"]);
  const twrByTime = new Map<string, number>();
  rebased.points.forEach((pt) => twrByTime.set(pt.time, pt.value));

  const hoverSeries: HoverSeriesDef[] = [
    {
      label: i18n.portfolioTwrLabel || "",
      color: tokens.seriesCeladon,
      privacy: false,
      values: twrByTime,
      format: (val: number | null | undefined) => PingFinCharts.formatSignedPct(val),
      valueClass: (val: number | null | undefined) => PingFinCharts.deltaClass(val),
    },
  ];
  const plottedBenchmarks: PlottedBenchmark[] = [];

  const byKey = new Map<string, InvBenchmarkSeries>();
  for (const entry of extractPayloadBenchmarks(payload)) {
    if (entry && entry.key) byKey.set(entry.key, entry);
  }
  const firstPt = points[0];
  const lastPt = points[points.length - 1];
  if (activeBenchmarks.length > 0 && firstPt && lastPt) {
    const minTime = firstPt.time;
    const maxTime = lastPt.time;
    activeBenchmarks.forEach((key, idx) => {
      const entry = byKey.get(key);
      if (!entry || !Array.isArray(entry.points) || entry.points.length === 0) return;
      const filtered = entry.points.filter((pt) => pt.time >= minTime && pt.time <= maxTime);
      const rebasedBench = PingFinCharts.rebaseTwrSeries(
        filtered,
        activeRange === "ALL",
        (pt) => pt.value
      );
      if (!rebasedBench || rebasedBench.points.length === 0) return;
      const color = benchmarkColor(idx, tokens);
      const lineColor = PingFinCharts.hexToRgba(color, 0.82);
      const label = entry.label || benchmarkLabels.get(key) || i18n.benchmarkLabel || key;
      const benchByTime = new Map<string, number>();
      rebasedBench.points.forEach((pt) => benchByTime.set(pt.time, pt.value));
      const benchSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: lineColor,
        lineWidth: 2,
        lineStyle: LightweightCharts.LineStyle.Solid,
        title: label,
        priceFormat: { type: "custom", formatter: PingFinCharts.formatPercentAxis },
        priceScaleId: "left",
      });
      benchSeries.setData(rebasedBench.points);
      hoverSeries.push({
        label,
        color,
        privacy: false,
        values: benchByTime,
        format: (val: number | null | undefined) => PingFinCharts.formatSignedPct(val),
        valueClass: (val: number | null | undefined) => PingFinCharts.deltaClass(val),
      });
      plottedBenchmarks.push({ key, label, color, rebased: rebasedBench, byTime: benchByTime });
    });
  }

  updateBenchmarkStatus(
    activeBenchmarks
      .filter((key) => {
        const entry = byKey.get(key);
        return !entry || !Array.isArray(entry.points) || entry.points.length === 0;
      })
      .map((key) => {
        const entry = byKey.get(key);
        return { key, label: entry && entry.label ? entry.label : benchmarkLabels.get(key) || key };
      }),
    i18n
  );

  const twrSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesCeladon,
    lineWidth: 3,
    lineStyle: LightweightCharts.LineStyle.Solid,
    title: i18n.twrLabel || "",
    priceFormat: { type: "custom", formatter: PingFinCharts.formatPercentAxis },
    priceScaleId: "left",
  });
  twrSeries.setData(rebased.points);
  twrSeries.createPriceLine({
    price: 0,
    color: tokens.borderStrong,
    lineWidth: 1,
    lineStyle: LightweightCharts.LineStyle.Dashed,
    axisLabelVisible: false,
  });

  const onlyBench = plottedBenchmarks[0];
  if (plottedBenchmarks.length === 1 && onlyBench) {
    hoverSeries.push({
      label: i18n.spreadShort || "",
      color: null,
      privacy: false,
      valueAt: (timeKey: string) => {
        const twrVal = twrByTime.get(timeKey);
        const benchVal = onlyBench.byTime.get(timeKey);
        if (typeof twrVal !== "number" || typeof benchVal !== "number") return null;
        return twrVal - benchVal;
      },
      format: (val: number | null | undefined) => PingFinCharts.formatSignedPct(val),
      valueClass: (val: number | null | undefined) => PingFinCharts.deltaClass(val),
    });
  }

  return { hoverSeries, plottedBenchmarks };
}

export function renderValueSeries(
  chart: LwcChartApi,
  points: InvPerformancePoint[],
  currency: string,
  tokens: ChartTokens,
  i18n: Partial<InvestmentsI18n>
): HoverSeriesDef[] {
  syncChartLegend(["value", "cost"]);
  updateBenchmarkStatus([], i18n);
  const pointsByTime = new Map<string, InvPerformancePoint>();
  points.forEach((pt) => pointsByTime.set(pt.time, pt));

  const valSeries = chart.addSeries(LightweightCharts.AreaSeries, {
    lineColor: tokens.seriesIndigo,
    topColor: "rgba(46, 64, 87, 0.16)",
    bottomColor: "rgba(46, 64, 87, 0.01)",
    lineWidth: 2,
    title: (i18n.valueLabel || "").replace("__CCY__", currency),
    priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
    priceScaleId: "left",
  });
  valSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.value })));

  const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
    color: tokens.seriesSlate,
    lineWidth: 2,
    lineStyle: 2,
    title: (i18n.costLabel || "").replace("__CCY__", currency),
    priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
    priceScaleId: "left",
  });
  costSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.cost_basis })));

  return [
    {
      label: i18n.valueShort || "",
      color: tokens.seriesIndigo,
      privacy: true,
      valueAt: (timeKey: string) => {
        const pt = pointsByTime.get(timeKey);
        return pt ? pt.value : null;
      },
      format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, currency),
    },
    {
      label: i18n.costShort || "",
      color: tokens.seriesSlate,
      privacy: true,
      valueAt: (timeKey: string) => {
        const pt = pointsByTime.get(timeKey);
        return pt ? pt.cost_basis : null;
      },
      format: (val: number | null | undefined) => PingFinCharts.formatCurrencyValue(val, currency),
    },
    {
      label: i18n.plShort || "",
      color: null,
      privacy: true,
      valueAt: (timeKey: string) => pointsByTime.get(timeKey) || null,
      parts: (pt: InvPerformancePoint | null | undefined): HoverPart[] => {
        if (!pt) return [{ text: "-", privacy: true, className: "" }];
        const pl = pt.value - pt.cost_basis;
        const plPct = pt.cost_basis > 0 ? (pl / pt.cost_basis) * 100 : null;
        const cls = PingFinCharts.deltaClass(pl);
        const parts: HoverPart[] = [
          { text: PingFinCharts.formatSignedCurrency(pl, currency), privacy: true, className: cls },
        ];
        if (plPct !== null && Number.isFinite(plPct)) {
          parts.push({
            text: "(" + PingFinCharts.formatSignedPct(plPct) + ")",
            privacy: false,
            className: cls,
          });
        }
        return parts;
      },
    },
  ];
}

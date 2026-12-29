import type {
  ChartTokens,
  HoverOverlayHandle,
  HoverOverlayOptions,
  HoverPart,
  HoverSeriesDef,
  RebasedTwrResult,
  ResizeTarget,
  TimePoint,
  ValuePoint,
} from "./types/api";
import {
  deltaClass,
  formatAxisNumber,
  formatCurrencyValue,
  formatPercentAxis,
  formatSignedCurrency,
  formatSignedPct,
  hexToRgba,
  renderEmptyState,
} from "./charts_format";

function readTokens(): ChartTokens {
  const styles = getComputedStyle(document.documentElement);
  const get = (name: string, fallback: string): string => styles.getPropertyValue(name).trim() || fallback;
  return {
    inkPrimary: get("--color-ink-primary", "#1f201d"),
    inkSecondary: get("--color-ink-secondary", "#585952"),
    inkMuted: get("--color-ink-muted", "#7b7b72"),
    borderSubtle: get("--color-border-subtle", "#ded8cb"),
    borderStrong: get("--color-border-strong", "#c7c0b0"),
    accentPrimary: get("--color-accent-primary", "#2e4057"),
    seriesIndigo: get("--color-series-indigo", "#2e4057"),
    seriesIndigo4: get("--color-series-indigo-4", "#607a97"),
    seriesCeladon: get("--color-series-celadon", "#5d7a6e"),
    seriesOchre: get("--color-series-ochre", "#b38846"),
    seriesOchre3: get("--color-series-ochre-3", "#855f2a"),
    seriesTerracotta: get("--color-series-terracotta", "#a65446"),
    seriesPlum: get("--color-series-plum", "#6e586b"),
    seriesPlum3: get("--color-series-plum-3", "#4a3747"),
    seriesSlate: get("--color-series-slate", "#6d7678"),
    gain: get("--color-gain", "#2e6b4f"),
    loss: get("--color-loss", "#9c4136"),
  };
}

function createChart(container: HTMLElement, height?: number, tokens?: ChartTokens): LwcChartApi {
  const t = tokens || readTokens();
  const chart = LightweightCharts.createChart(container, {
    width: container.clientWidth || 640,
    height: height || container.clientHeight || 300,
    layout: {
      background: { type: "solid", color: "transparent" },
      textColor: t.inkSecondary,
      fontFamily: '"IBM Plex Mono", monospace',
      fontSize: 11,
      attributionLogo: false,
    },
    grid: {
      vertLines: { color: "rgba(31, 32, 29, 0.06)" },
      horzLines: { color: "rgba(31, 32, 29, 0.08)" },
    },
    crosshair: {
      vertLine: {
        color: "rgba(46, 64, 87, 0.35)",
        width: 1,
        style: 2,
        labelBackgroundColor: t.accentPrimary,
      },
      horzLine: {
        color: "rgba(46, 64, 87, 0.25)",
        width: 1,
        style: 2,
        labelVisible: false,
        labelBackgroundColor: t.accentPrimary,
      },
    },
    leftPriceScale: {
      visible: true,
      borderVisible: false,
      scaleMargins: { top: 0.12, bottom: 0.12 },
    },
    rightPriceScale: {
      visible: false,
    },
    timeScale: {
      borderVisible: false,
      rightOffset: 2,
    },
  });
  const origAddSeries = chart.addSeries.bind(chart);
  chart.addSeries = function (definition, options, paneIndex) {
    const merged = Object.assign(
      {
        priceScaleId: "left",
        lastValueVisible: false,
        priceLineVisible: false,
      },
      options || {}
    );
    return paneIndex === undefined
      ? origAddSeries(definition, merged)
      : origAddSeries(definition, merged, paneIndex);
  };
  return chart;
}

function findHoverPanel(container: HTMLElement | null): HTMLElement | null {
  if (!container) return null;
  const parent = container.parentElement;
  if (!parent) return null;
  let panel = parent.querySelector<HTMLElement>("[data-chart-hover]");
  if (!panel) {
    panel = document.createElement("div");
    panel.className = "chart-hover-panel";
    panel.setAttribute("data-chart-hover", "");
    panel.hidden = true;
    parent.appendChild(panel);
  }
  return panel;
}

function hideHoverOverlay(container: HTMLElement | null): void {
  const panel = findHoverPanel(container);
  if (!panel) return;
  panel.hidden = true;
  panel.textContent = "";
}

function hoverValueParts(def: HoverSeriesDef, raw: unknown): HoverPart[] {
  if (typeof def.parts === "function") {
    return def.parts(raw) || [];
  }
  if (typeof def.format === "function") {
    const text = def.format(raw);
    return [
      {
        text,
        privacy: Boolean(def.privacy),
        className: def.valueClass ? def.valueClass(raw) : "",
      },
    ];
  }
  return [
    {
      text: raw === null || raw === undefined ? "-" : String(raw),
      privacy: Boolean(def.privacy),
      className: "",
    },
  ];
}

function bindHoverOverlay(
  chart: LwcChartApi,
  container: HTMLElement,
  options?: HoverOverlayOptions
): HoverOverlayHandle {
  const panel = findHoverPanel(container);
  const seriesDefs = options && Array.isArray(options.series) ? options.series : [];
  if (!panel) {
    return { hide: function () {} };
  }

  function hide(): void {
    if (!panel) return;
    panel.hidden = true;
    panel.textContent = "";
  }

  function valueFor(def: HoverSeriesDef, dateKey: string, param: LwcMouseEventParams): unknown {
    if (typeof def.valueAt === "function") {
      return def.valueAt(dateKey, param);
    }
    if (def.values && typeof def.values.get === "function") {
      return def.values.get(dateKey);
    }
    return null;
  }

  function render(dateKey: string, param: LwcMouseEventParams): void {
    if (!panel) return;
    const rows: Array<{ def: HoverSeriesDef; raw: unknown }> = [];
    for (const def of seriesDefs) {
      if (!def) continue;
      if (typeof def.visible === "function" && !def.visible()) continue;
      const raw = valueFor(def, dateKey, param);
      rows.push({ def, raw });
    }
    if (rows.length === 0) {
      hide();
      return;
    }
    panel.textContent = "";
    const dateEl = document.createElement("div");
    dateEl.className = "chart-hover-date";
    dateEl.textContent = dateKey;
    panel.appendChild(dateEl);
    for (const row of rows) {
      const rowEl = document.createElement("div");
      rowEl.className = "chart-hover-row";
      const swatch = document.createElement("span");
      swatch.className = "chart-hover-swatch" + (row.def.color ? "" : " chart-hover-swatch--empty");
      if (row.def.color) {
        swatch.style.backgroundColor = row.def.color;
      }
      rowEl.appendChild(swatch);
      const labelEl = document.createElement("span");
      labelEl.className = "chart-hover-label";
      labelEl.textContent = row.def.label || "";
      rowEl.appendChild(labelEl);
      const valuesEl = document.createElement("span");
      valuesEl.className = "chart-hover-values";
      const parts = hoverValueParts(row.def, row.raw);
      for (const part of parts) {
        const valueEl = document.createElement("span");
        let cls = "chart-hover-value mono";
        if (part.privacy) cls += " privacy-mask";
        if (part.className) cls += " " + part.className;
        valueEl.className = cls;
        valueEl.textContent = part.text;
        valuesEl.appendChild(valueEl);
      }
      rowEl.appendChild(valuesEl);
      panel.appendChild(rowEl);
    }
    panel.hidden = false;
  }

  chart.subscribeCrosshairMove(function (param) {
    if (!param || !param.time || !param.point || param.point.x < 0 || param.point.y < 0) {
      hide();
      return;
    }
    const dateKey = typeof param.time === "string" ? param.time : "";
    if (!dateKey) {
      hide();
      return;
    }
    render(dateKey, param);
  });
  hide();
  return { hide };
}

function readI18n<T extends Record<string, string> = Record<string, string>>(id: string): Partial<T> {
  const el = document.getElementById(id);
  if (!el) return {};
  try {
    return JSON.parse(el.textContent || "{}") as Partial<T>;
  } catch {
    return {};
  }
}

function bindResize(getTargets: () => ResizeTarget[]): () => void {
  const handler = function (): void {
    for (const item of getTargets()) {
      if (item && item.chart && item.container && item.container.clientWidth > 0) {
        item.chart.applyOptions({ width: item.container.clientWidth });
      }
    }
  };
  window.addEventListener("resize", handler);
  return function (): void {
    window.removeEventListener("resize", handler);
  };
}

function rangeCutoffIso(lastIso: string, rangeKey: string): string | null {
  if (!lastIso || rangeKey === "ALL") return null;
  const last = new Date(lastIso + "T00:00:00Z");
  if (Number.isNaN(last.getTime())) return null;
  if (rangeKey === "YTD") {
    return last.getUTCFullYear() + "-01-01";
  }
  const cutoff = new Date(last);
  if (rangeKey === "1M") {
    cutoff.setUTCDate(cutoff.getUTCDate() - 30);
  } else if (rangeKey === "3M") {
    cutoff.setUTCDate(cutoff.getUTCDate() - 90);
  } else if (rangeKey === "1Y") {
    cutoff.setUTCFullYear(cutoff.getUTCFullYear() - 1);
  } else if (rangeKey === "3Y") {
    cutoff.setUTCFullYear(cutoff.getUTCFullYear() - 3);
  } else if (rangeKey === "5Y") {
    cutoff.setUTCFullYear(cutoff.getUTCFullYear() - 5);
  } else {
    return null;
  }
  return cutoff.toISOString().slice(0, 10);
}

function isRangeAvailable(series: readonly TimePoint[] | null | undefined, rangeKey: string): boolean {
  if (!series || series.length === 0) return false;
  if (rangeKey === "ALL") return true;
  const first = series[0];
  const last = series[series.length - 1];
  if (!first || !last) return false;
  const lastIso = last.time;
  const cutoffIso = rangeCutoffIso(lastIso, rangeKey);
  if (!cutoffIso) return false;
  if (rangeKey === "YTD") {
    return first.time <= lastIso.slice(0, 4) + "-01-07";
  }
  return first.time <= cutoffIso;
}

function filterByRange<T extends TimePoint>(series: readonly T[] | null | undefined, rangeKey: string): T[] {
  if (!series || series.length === 0) return [];
  if (rangeKey === "ALL") return Array.from(series);
  const last = series[series.length - 1];
  if (!last) return [];
  const cutoffIso = rangeCutoffIso(last.time, rangeKey);
  if (!cutoffIso) return Array.from(series);
  const filtered = series.filter((pt) => pt.time >= cutoffIso);
  return filtered.length > 0 ? filtered : Array.from(series);
}

function rebaseTwrSeries<T extends TimePoint & { twr_pct?: number | null }>(
  points: readonly T[] | null | undefined,
  isAll: boolean,
  getTwrPct?: (pt: T) => number | null | undefined
): RebasedTwrResult {
  const read = getTwrPct || ((pt: T) => pt.twr_pct);
  if (!points || points.length === 0) {
    return { points: [], windowTwr: null };
  }
  if (isAll) {
    const out: ValuePoint[] = [];
    for (let i = 0; i < points.length; i++) {
      const pt = points[i];
      if (!pt) continue;
      const val = read(pt);
      if (typeof val === "number" && Number.isFinite(val)) {
        out.push({ time: pt.time, value: val });
      }
    }
    const lastOut = out[out.length - 1];
    return {
      points: out,
      windowTwr: lastOut ? lastOut.value : null,
    };
  }
  let baseIdx = -1;
  let baseFactor = 0;
  for (let i = 0; i < points.length; i++) {
    const pt = points[i];
    if (!pt) continue;
    const val = read(pt);
    if (typeof val === "number" && Number.isFinite(val)) {
      const factor = 1 + val / 100;
      if (factor > 0) {
        baseIdx = i;
        baseFactor = factor;
        break;
      }
    }
  }
  if (baseIdx === -1) {
    return { points: [], windowTwr: null };
  }
  const out: ValuePoint[] = [];
  for (let i = baseIdx; i < points.length; i++) {
    const pt = points[i];
    if (!pt) continue;
    const val = read(pt);
    if (typeof val === "number" && Number.isFinite(val)) {
      const rebased = ((1 + val / 100) / baseFactor - 1) * 100;
      out.push({
        time: pt.time,
        value: Math.round(rebased * 10000) / 10000,
      });
    }
  }
  const lastOut = out[out.length - 1];
  return {
    points: out,
    windowTwr: lastOut ? lastOut.value : null,
  };
}

function syncRangeButtons(
  buttons: Iterable<HTMLButtonElement>,
  series: readonly TimePoint[] | null | undefined,
  activeRange: string
): string {
  let nextRange = activeRange || "ALL";
  if (!isRangeAvailable(series, nextRange)) {
    nextRange = "ALL";
  }
  for (const btn of buttons) {
    const key = btn.dataset.range || "ALL";
    const enabled = isRangeAvailable(series, key);
    btn.disabled = !enabled;
    btn.setAttribute("aria-disabled", enabled ? "false" : "true");
    const active = enabled && key === nextRange;
    btn.classList.toggle("is-active", active);
    btn.setAttribute("aria-pressed", active ? "true" : "false");
  }
  return nextRange;
}

window.PingFinCharts = {
  readTokens,
  hexToRgba,
  createChart,
  bindHoverOverlay,
  hideHoverOverlay,
  readI18n,
  bindResize,
  rangeCutoffIso,
  isRangeAvailable,
  filterByRange,
  rebaseTwrSeries,
  syncRangeButtons,
  deltaClass,
  formatSignedPct,
  formatCurrencyValue,
  formatAxisNumber,
  formatPercentAxis,
  formatSignedCurrency,
  renderEmptyState,
};

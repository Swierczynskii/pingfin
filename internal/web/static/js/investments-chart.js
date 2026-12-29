(() => {
  // internal/web/frontend/investments_chart_render.ts
  function benchmarkColor(idx, tokens) {
    const palette = [
      tokens.seriesOchre,
      tokens.seriesIndigo,
      tokens.seriesTerracotta,
      tokens.seriesPlum,
      tokens.seriesSlate,
      tokens.seriesIndigo4,
      tokens.seriesOchre3,
      tokens.seriesPlum3
    ];
    return palette[idx % palette.length] ?? tokens.seriesOchre;
  }
  function syncChartLegend(visibleKeys) {
    const visible = new Set(visibleKeys || []);
    document.querySelectorAll("[data-legend-series]").forEach((item) => {
      item.hidden = !visible.has(item.dataset.legendSeries || "");
    });
  }
  function updatePeriodDelta(points, currency, activeMode) {
    const item = document.getElementById("investments-period-delta-item");
    const deltaEl = document.getElementById("investments-period-delta");
    const deltaPctEl = document.getElementById("investments-period-delta-pct");
    if (!item || !deltaEl || !deltaPctEl)
      return;
    const startPt = points[0];
    const endPt = points[points.length - 1];
    if (activeMode !== "value" || !startPt || !endPt || points.length < 2) {
      item.hidden = true;
      return;
    }
    const deltaAmt = endPt.value - startPt.value;
    const deltaPct = startPt.value > 0 ? deltaAmt / startPt.value * 100 : null;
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
  function updateRangeTwrPill(rebased, rangeKey, i18n) {
    const pill = document.getElementById("investments-range-twr-pill");
    if (!pill)
      return;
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
  function updateBenchmarkLegend(rebasedTwr, plottedBenchmarks, activeMode, i18n) {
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
        (i18n.portfolioTwrLabel || "") + ": " + PingFinCharts.formatSignedPct(rebasedTwr.windowTwr)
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
  function updateBenchmarkStatus(noDataBenchmarks, i18n) {
    const el = document.getElementById("benchmark-chart-status");
    if (!el || !noDataBenchmarks || !noDataBenchmarks.length) {
      if (el) {
        el.hidden = true;
        el.textContent = "";
      }
      return;
    }
    el.hidden = false;
    el.textContent = noDataBenchmarks.map((b) => (i18n.benchmarkNoData || "Benchmark __LABEL__: no data available yet.").replace("__LABEL__", b.label || b.key)).join(" ");
  }
  function updateSummaryVisibility(hasData) {
    const summary = document.getElementById("investments-chart-summary");
    const defaultRow = document.getElementById("investments-period-default");
    if (!summary)
      return;
    summary.hidden = !hasData;
    if (defaultRow)
      defaultRow.hidden = false;
  }
  function extractPayloadBenchmarks(payload) {
    if (payload && Array.isArray(payload.benchmarks)) {
      return payload.benchmarks;
    }
    if (payload && payload.benchmark && Array.isArray(payload.benchmark_series)) {
      return [{ key: payload.benchmark, label: payload.benchmark, points: payload.benchmark_series }];
    }
    return [];
  }
  function renderTwrSeries(chart, payload, points, rebased, activeRange, activeBenchmarks, benchmarkLabels, tokens, i18n) {
    syncChartLegend(["twr"]);
    const twrByTime = new Map;
    rebased.points.forEach((pt) => twrByTime.set(pt.time, pt.value));
    const hoverSeries = [
      {
        label: i18n.portfolioTwrLabel || "",
        color: tokens.seriesCeladon,
        privacy: false,
        values: twrByTime,
        format: (val) => PingFinCharts.formatSignedPct(val),
        valueClass: (val) => PingFinCharts.deltaClass(val)
      }
    ];
    const plottedBenchmarks = [];
    const byKey = new Map;
    for (const entry of extractPayloadBenchmarks(payload)) {
      if (entry && entry.key)
        byKey.set(entry.key, entry);
    }
    const firstPt = points[0];
    const lastPt = points[points.length - 1];
    if (activeBenchmarks.length > 0 && firstPt && lastPt) {
      const minTime = firstPt.time;
      const maxTime = lastPt.time;
      activeBenchmarks.forEach((key, idx) => {
        const entry = byKey.get(key);
        if (!entry || !Array.isArray(entry.points) || entry.points.length === 0)
          return;
        const filtered = entry.points.filter((pt) => pt.time >= minTime && pt.time <= maxTime);
        const rebasedBench = PingFinCharts.rebaseTwrSeries(filtered, activeRange === "ALL", (pt) => pt.value);
        if (!rebasedBench || rebasedBench.points.length === 0)
          return;
        const color = benchmarkColor(idx, tokens);
        const lineColor = PingFinCharts.hexToRgba(color, 0.82);
        const label = entry.label || benchmarkLabels.get(key) || i18n.benchmarkLabel || key;
        const benchByTime = new Map;
        rebasedBench.points.forEach((pt) => benchByTime.set(pt.time, pt.value));
        const benchSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: lineColor,
          lineWidth: 2,
          lineStyle: LightweightCharts.LineStyle.Solid,
          title: label,
          priceFormat: { type: "custom", formatter: PingFinCharts.formatPercentAxis },
          priceScaleId: "left"
        });
        benchSeries.setData(rebasedBench.points);
        hoverSeries.push({
          label,
          color,
          privacy: false,
          values: benchByTime,
          format: (val) => PingFinCharts.formatSignedPct(val),
          valueClass: (val) => PingFinCharts.deltaClass(val)
        });
        plottedBenchmarks.push({ key, label, color, rebased: rebasedBench, byTime: benchByTime });
      });
    }
    updateBenchmarkStatus(activeBenchmarks.filter((key) => {
      const entry = byKey.get(key);
      return !entry || !Array.isArray(entry.points) || entry.points.length === 0;
    }).map((key) => {
      const entry = byKey.get(key);
      return { key, label: entry && entry.label ? entry.label : benchmarkLabels.get(key) || key };
    }), i18n);
    const twrSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesCeladon,
      lineWidth: 3,
      lineStyle: LightweightCharts.LineStyle.Solid,
      title: i18n.twrLabel || "",
      priceFormat: { type: "custom", formatter: PingFinCharts.formatPercentAxis },
      priceScaleId: "left"
    });
    twrSeries.setData(rebased.points);
    twrSeries.createPriceLine({
      price: 0,
      color: tokens.borderStrong,
      lineWidth: 1,
      lineStyle: LightweightCharts.LineStyle.Dashed,
      axisLabelVisible: false
    });
    const onlyBench = plottedBenchmarks[0];
    if (plottedBenchmarks.length === 1 && onlyBench) {
      hoverSeries.push({
        label: i18n.spreadShort || "",
        color: null,
        privacy: false,
        valueAt: (timeKey) => {
          const twrVal = twrByTime.get(timeKey);
          const benchVal = onlyBench.byTime.get(timeKey);
          if (typeof twrVal !== "number" || typeof benchVal !== "number")
            return null;
          return twrVal - benchVal;
        },
        format: (val) => PingFinCharts.formatSignedPct(val),
        valueClass: (val) => PingFinCharts.deltaClass(val)
      });
    }
    return { hoverSeries, plottedBenchmarks };
  }
  function renderValueSeries(chart, points, currency, tokens, i18n) {
    syncChartLegend(["value", "cost"]);
    updateBenchmarkStatus([], i18n);
    const pointsByTime = new Map;
    points.forEach((pt) => pointsByTime.set(pt.time, pt));
    const valSeries = chart.addSeries(LightweightCharts.AreaSeries, {
      lineColor: tokens.seriesIndigo,
      topColor: "rgba(46, 64, 87, 0.16)",
      bottomColor: "rgba(46, 64, 87, 0.01)",
      lineWidth: 2,
      title: (i18n.valueLabel || "").replace("__CCY__", currency),
      priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
      priceScaleId: "left"
    });
    valSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.value })));
    const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesSlate,
      lineWidth: 2,
      lineStyle: 2,
      title: (i18n.costLabel || "").replace("__CCY__", currency),
      priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
      priceScaleId: "left"
    });
    costSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.cost_basis })));
    return [
      {
        label: i18n.valueShort || "",
        color: tokens.seriesIndigo,
        privacy: true,
        valueAt: (timeKey) => {
          const pt = pointsByTime.get(timeKey);
          return pt ? pt.value : null;
        },
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency)
      },
      {
        label: i18n.costShort || "",
        color: tokens.seriesSlate,
        privacy: true,
        valueAt: (timeKey) => {
          const pt = pointsByTime.get(timeKey);
          return pt ? pt.cost_basis : null;
        },
        format: (val) => PingFinCharts.formatCurrencyValue(val, currency)
      },
      {
        label: i18n.plShort || "",
        color: null,
        privacy: true,
        valueAt: (timeKey) => pointsByTime.get(timeKey) || null,
        parts: (pt) => {
          if (!pt)
            return [{ text: "-", privacy: true, className: "" }];
          const pl = pt.value - pt.cost_basis;
          const plPct = pt.cost_basis > 0 ? pl / pt.cost_basis * 100 : null;
          const cls = PingFinCharts.deltaClass(pl);
          const parts = [
            { text: PingFinCharts.formatSignedCurrency(pl, currency), privacy: true, className: cls }
          ];
          if (plPct !== null && Number.isFinite(plPct)) {
            parts.push({
              text: "(" + PingFinCharts.formatSignedPct(plPct) + ")",
              privacy: false,
              className: cls
            });
          }
          return parts;
        }
      }
    ];
  }

  // internal/web/frontend/investments-chart.ts
  var I18N = PingFinCharts.readI18n("investments-i18n");
  var activeChart = null;
  var activeOverlay = null;
  var unbindResize = null;
  var activeFetchController = null;
  var requestSeq = 0;
  var cachedPayload = null;
  var activeMode = "value";
  var activeRange = "ALL";
  var activeBenchmarks = [];
  var modeFlashTimer = null;
  var benchmarkLabels = new Map;
  function destroyChart() {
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
  function buildSeriesUrl(baseUrl, benchmarks) {
    if (!Array.isArray(benchmarks) || benchmarks.length === 0)
      return baseUrl;
    const sep = baseUrl.indexOf("?") === -1 ? "?" : "&";
    const params = benchmarks.map((k) => "benchmark=" + encodeURIComponent(k)).join("&");
    return baseUrl + sep + params;
  }
  function renderChartSeries(container, payload, mode) {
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
    let plottedBenchmarks = [];
    let hoverSeries;
    if (mode === "twr") {
      const res = renderTwrSeries(chart, payload, points, rebased, activeRange, activeBenchmarks, benchmarkLabels, tokens, I18N);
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
  function flashTwrModeButton() {
    const twrBtn = document.querySelector('[data-chart-mode="twr"]');
    if (!twrBtn)
      return;
    twrBtn.classList.remove("is-mode-flash");
    twrBtn.offsetWidth;
    twrBtn.classList.add("is-mode-flash");
    if (modeFlashTimer)
      clearTimeout(modeFlashTimer);
    modeFlashTimer = setTimeout(function() {
      twrBtn.classList.remove("is-mode-flash");
      modeFlashTimer = null;
    }, 350);
  }
  function syncBenchmarkControls() {
    const chips = Array.from(document.querySelectorAll(".benchmark-chip"));
    const isTwr = activeMode === "twr";
    const tokens = PingFinCharts.readTokens();
    const availableKeys = new Set;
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
      const swatch = chip.querySelector(".benchmark-chip-swatch");
      if (swatch)
        swatch.style.backgroundColor = isSelected ? benchmarkColor(idx, tokens) : "";
    });
  }
  function syncModeButtons() {
    document.querySelectorAll("[data-chart-mode]").forEach((b) => {
      const isActive = b.dataset.chartMode === activeMode;
      b.classList.toggle("is-active", isActive);
      b.setAttribute("aria-pressed", isActive ? "true" : "false");
    });
    syncBenchmarkControls();
  }
  function loadAndRender(container, baseUrl, rangeButtons) {
    if (activeFetchController) {
      activeFetchController.abort();
    }
    const controller = typeof AbortController !== "undefined" ? new AbortController : null;
    activeFetchController = controller;
    const seq = ++requestSeq;
    const fetchOpts = controller ? { signal: controller.signal } : undefined;
    fetch(buildSeriesUrl(baseUrl, activeBenchmarks), fetchOpts).then((res) => {
      if (!res.ok)
        throw new Error("http " + res.status);
      return res.json();
    }).then((payload) => {
      if (seq !== requestSeq || !container.isConnected)
        return;
      cachedPayload = payload;
      const allPoints = payload && payload.series ? payload.series : [];
      if (rangeButtons) {
        activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
      }
      renderChartSeries(container, payload, activeMode);
    }).catch((err) => {
      const errName = err && typeof err === "object" && "name" in err ? err.name : "";
      if (errName === "AbortError" || seq !== requestSeq || !container.isConnected)
        return;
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
  function initPerformanceChart() {
    destroyChart();
    const container = document.getElementById("investments-performance-chart");
    if (!container || typeof LightweightCharts === "undefined")
      return;
    const seriesUrl = container.dataset.seriesUrl;
    if (!seriesUrl)
      return;
    const rangeButtons = Array.from(document.querySelectorAll("[data-range]"));
    rangeButtons.forEach((btn) => {
      btn.onclick = function() {
        if (btn.disabled)
          return;
        activeRange = btn.dataset.range || "ALL";
        const allPoints = cachedPayload && cachedPayload.series ? cachedPayload.series : [];
        activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
        if (cachedPayload)
          renderChartSeries(container, cachedPayload, activeMode);
      };
    });
    document.querySelectorAll("[data-chart-mode]").forEach((btn) => {
      btn.onclick = function() {
        activeMode = btn.dataset.chartMode || "value";
        syncModeButtons();
        if (cachedPayload)
          renderChartSeries(container, cachedPayload, activeMode);
      };
    });
    syncModeButtons();
    document.querySelectorAll(".benchmark-chip").forEach((chip) => {
      chip.onclick = function() {
        const key = chip.dataset.benchmarkKey || "";
        if (!key)
          return;
        const idx = activeBenchmarks.indexOf(key);
        if (activeMode !== "twr") {
          activeMode = "twr";
          if (idx === -1)
            activeBenchmarks.push(key);
          flashTwrModeButton();
          syncModeButtons();
        } else {
          if (idx === -1)
            activeBenchmarks.push(key);
          else
            activeBenchmarks.splice(idx, 1);
          syncBenchmarkControls();
        }
        loadAndRender(container, seriesUrl, rangeButtons);
      };
    });
    loadAndRender(container, seriesUrl, rangeButtons);
  }
  document.addEventListener("DOMContentLoaded", initPerformanceChart);
  document.body.addEventListener("htmx:beforeSwap", function(evt) {
    const target = evt.target;
    if (!target || target.id !== "investments-workspace")
      return;
    if (activeFetchController) {
      activeFetchController.abort();
      activeFetchController = null;
    }
    requestSeq += 1;
    destroyChart();
  });
  document.body.addEventListener("htmx:afterSwap", function(evt) {
    const target = evt.target;
    if (target && target.id === "investments-workspace")
      initPerformanceChart();
  });
})();

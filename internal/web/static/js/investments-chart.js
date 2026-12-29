(function () {
  const I18N = PingFinCharts.readI18n("investments-i18n");
  let activeChart = null;
  let activeOverlay = null;
  let unbindResize = null;
  let activeFetchController = null;
  let requestSeq = 0;
  let cachedPayload = null;
  let activeMode = "value";
  let activeRange = "ALL";
  let activeBenchmarks = [];
  let modeFlashTimer = null;
  const benchmarkLabels = new Map();
  function benchmarkPalette(tokens) {
    return [
      tokens.seriesOchre, tokens.seriesIndigo, tokens.seriesTerracotta, tokens.seriesPlum,
      tokens.seriesSlate, tokens.seriesIndigo4, tokens.seriesOchre3, tokens.seriesPlum3,
    ];
  }
  function benchmarkColor(idx, tokens) {
    const palette = benchmarkPalette(tokens);
    return palette[idx % palette.length];
  }
  function destroyChart() {
    if (activeOverlay) { activeOverlay.hide(); activeOverlay = null; }
    if (activeChart) { activeChart.remove(); activeChart = null; }
    if (unbindResize) { unbindResize(); unbindResize = null; }
  }
  function syncChartLegend(visibleKeys) {
    const visible = new Set(visibleKeys || []);
    document.querySelectorAll("[data-legend-series]").forEach((item) => {
      item.hidden = !visible.has(item.dataset.legendSeries);
    });
  }

  function updatePeriodDelta(points, currency) {
    const item = document.getElementById("investments-period-delta-item");
    const deltaEl = document.getElementById("investments-period-delta");
    const deltaPctEl = document.getElementById("investments-period-delta-pct");
    if (!item || !deltaEl || !deltaPctEl) return;
    if (activeMode !== "value" || !points || points.length < 2) {
      item.hidden = true;
      return;
    }
    const startPt = points[0];
    const endPt = points[points.length - 1];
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

  function updateRangeTwrPill(rebased, rangeKey) {
    const pill = document.getElementById("investments-range-twr-pill");
    if (!pill) return;
    if (!rebased || rebased.windowTwr === null) {
      pill.hidden = true;
      pill.textContent = "";
      pill.className = "chart-return-pill mono";
      return;
    }
    const rangeLabel = rangeKey === "ALL" ? I18N.rangeAll : rangeKey;
    const prefix = I18N.twrPill.replace("__RANGE__", rangeLabel);
    const cls = PingFinCharts.deltaClass(rebased.windowTwr);
    pill.textContent = prefix + ": " + PingFinCharts.formatSignedPct(rebased.windowTwr);
    pill.className = "chart-return-pill mono" + (cls ? " " + cls : "");
    pill.hidden = false;
  }

  function updateBenchmarkLegend(rebasedTwr, plottedBenchmarks) {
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
        I18N.portfolioTwrLabel + ": " + PingFinCharts.formatSignedPct(rebasedTwr.windowTwr),
      ];
      for (const item of items) {
        if (item.rebased && item.rebased.windowTwr !== null) {
          parts.push(item.label + ": " + PingFinCharts.formatSignedPct(item.rebased.windowTwr));
        }
      }
      if (items.length === 1 && items[0].rebased && items[0].rebased.windowTwr !== null) {
        const spread = rebasedTwr.windowTwr - items[0].rebased.windowTwr;
        parts.push(I18N.spreadShort + ": " + PingFinCharts.formatSignedPct(spread));
      }
      readout.textContent = parts.join(" · ");
      readout.hidden = false;
    }
  }

  function updateBenchmarkStatus(noDataBenchmarks) {
    const el = document.getElementById("benchmark-chart-status");
    if (!el || !noDataBenchmarks || !noDataBenchmarks.length) {
      if (el) { el.hidden = true; el.textContent = ""; }
      return;
    }
    el.hidden = false;
    el.textContent = noDataBenchmarks.map((b) => (I18N.benchmarkNoData || "Benchmark __LABEL__: no data available yet.").replace("__LABEL__", b.label || b.key)).join(" ");
  }

  function updateSummaryVisibility(hasData) {
    const summary = document.getElementById("investments-chart-summary");
    const defaultRow = document.getElementById("investments-period-default");
    if (!summary) return;
    summary.hidden = !hasData;
    if (defaultRow) defaultRow.hidden = false;
  }

  function buildSeriesUrl(baseUrl, benchmarks) {
    if (!Array.isArray(benchmarks) || benchmarks.length === 0) return baseUrl;
    const sep = baseUrl.indexOf("?") === -1 ? "?" : "&";
    const params = benchmarks.map((k) => "benchmark=" + encodeURIComponent(k)).join("&");
    return baseUrl + sep + params;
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

  function renderChartSeries(container, payload, mode) {
    destroyChart();
    container.textContent = "";
    PingFinCharts.hideHoverOverlay(container);

    const allPoints = payload && payload.series ? payload.series : [];
    const points = PingFinCharts.filterByRange(allPoints, activeRange);
    if (points.length === 0) {
      PingFinCharts.renderEmptyState(container, I18N.empty);
      updatePeriodDelta([], "");
      updateRangeTwrPill(null, activeRange);
      updateBenchmarkLegend(null, []);
      updateBenchmarkStatus([]);
      syncChartLegend([]);
      updateSummaryVisibility(false);
      return;
    }

    const rebased = PingFinCharts.rebaseTwrSeries(points, activeRange === "ALL");
    updatePeriodDelta(points, payload.currency);
    updateRangeTwrPill(rebased, activeRange);

    const tokens = PingFinCharts.readTokens();
    const chart = PingFinCharts.createChart(container, container.clientHeight || 340, tokens);
    activeChart = chart;

    const pointsByTime = new Map();
    points.forEach((pt) => pointsByTime.set(pt.time, pt));
    const twrByTime = new Map();
    rebased.points.forEach((pt) => twrByTime.set(pt.time, pt.value));

    const currency = payload.currency || "";
    const hoverSeries = [];
    const plottedBenchmarks = [];

    if (mode === "twr") {
      syncChartLegend(["twr"]);
      hoverSeries.push({
        label: I18N.portfolioTwrLabel,
        color: tokens.seriesCeladon,
        privacy: false,
        values: twrByTime,
        format: (val) => PingFinCharts.formatSignedPct(val),
        valueClass: (val) => PingFinCharts.deltaClass(val),
      });

      const byKey = new Map();
      for (const entry of extractPayloadBenchmarks(payload)) {
        if (entry && entry.key) byKey.set(entry.key, entry);
      }
      if (activeBenchmarks.length > 0) {
        const minTime = points[0].time;
        const maxTime = points[points.length - 1].time;
        activeBenchmarks.forEach((key, idx) => {
          const entry = byKey.get(key);
          if (!entry || !Array.isArray(entry.points) || entry.points.length === 0) return;
          const filtered = entry.points.filter((pt) => pt.time >= minTime && pt.time <= maxTime);
          const rebasedBench = PingFinCharts.rebaseTwrSeries(filtered, activeRange === "ALL", (pt) => pt.value);
          if (!rebasedBench || rebasedBench.points.length === 0) return;
          const color = benchmarkColor(idx, tokens);
          const lineColor = PingFinCharts.hexToRgba(color, 0.82);
          const label = entry.label || benchmarkLabels.get(key) || I18N.benchmarkLabel;
          const benchByTime = new Map();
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
            label: label,
            color: color,
            privacy: false,
            values: benchByTime,
            format: (val) => PingFinCharts.formatSignedPct(val),
            valueClass: (val) => PingFinCharts.deltaClass(val),
          });
          plottedBenchmarks.push({ key, label, color, rebased: rebasedBench, byTime: benchByTime });
        });
      }

      updateBenchmarkStatus(activeBenchmarks.filter((key) => {
        const entry = byKey.get(key);
        return !entry || !Array.isArray(entry.points) || entry.points.length === 0;
      }).map((key) => {
        const entry = byKey.get(key);
        return { key, label: entry && entry.label ? entry.label : (benchmarkLabels.get(key) || key) };
      }));

      const twrSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: tokens.seriesCeladon,
        lineWidth: 3,
        lineStyle: LightweightCharts.LineStyle.Solid,
        title: I18N.twrLabel,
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

      if (plottedBenchmarks.length === 1) {
        const onlyBench = plottedBenchmarks[0];
        hoverSeries.push({
          label: I18N.spreadShort,
          color: null,
          privacy: false,
          valueAt: (timeKey) => {
            const twrVal = twrByTime.get(timeKey);
            const benchVal = onlyBench.byTime.get(timeKey);
            if (typeof twrVal !== "number" || typeof benchVal !== "number") return null;
            return twrVal - benchVal;
          },
          format: (val) => PingFinCharts.formatSignedPct(val),
          valueClass: (val) => PingFinCharts.deltaClass(val),
        });
      }
    } else {
      syncChartLegend(["value", "cost"]);
      updateBenchmarkStatus([]);
      const valSeries = chart.addSeries(LightweightCharts.AreaSeries, {
        lineColor: tokens.seriesIndigo,
        topColor: "rgba(46, 64, 87, 0.16)",
        bottomColor: "rgba(46, 64, 87, 0.01)",
        lineWidth: 2,
        title: I18N.valueLabel.replace("__CCY__", currency),
        priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
        priceScaleId: "left",
      });
      valSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.value })));

      const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: tokens.seriesSlate,
        lineWidth: 2,
        lineStyle: 2,
        title: I18N.costLabel.replace("__CCY__", currency),
        priceFormat: { type: "custom", formatter: PingFinCharts.formatAxisNumber },
        priceScaleId: "left",
      });
      costSeries.setData(points.map((pt) => ({ time: pt.time, value: pt.cost_basis })));

      hoverSeries.push(
        {
          label: I18N.valueShort,
          color: tokens.seriesIndigo,
          privacy: true,
          valueAt: (timeKey) => {
            const pt = pointsByTime.get(timeKey);
            return pt ? pt.value : null;
          },
          format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
        },
        {
          label: I18N.costShort,
          color: tokens.seriesSlate,
          privacy: true,
          valueAt: (timeKey) => {
            const pt = pointsByTime.get(timeKey);
            return pt ? pt.cost_basis : null;
          },
          format: (val) => PingFinCharts.formatCurrencyValue(val, currency),
        },
        {
          label: I18N.plShort,
          color: null,
          privacy: true,
          valueAt: (timeKey) => pointsByTime.get(timeKey) || null,
          parts: (pt) => {
            if (!pt) return [{ text: "-", privacy: true, className: "" }];
            const pl = pt.value - pt.cost_basis;
            const plPct = pt.cost_basis > 0 ? (pl / pt.cost_basis) * 100 : null;
            const cls = PingFinCharts.deltaClass(pl);
            const parts = [
              { text: PingFinCharts.formatSignedCurrency(pl, currency), privacy: true, className: cls },
            ];
            if (plPct !== null && Number.isFinite(plPct)) {
              parts.push({ text: "(" + PingFinCharts.formatSignedPct(plPct) + ")", privacy: false, className: cls });
            }
            return parts;
          },
        }
      );
    }

    updateBenchmarkLegend(rebased, plottedBenchmarks);
    updateSummaryVisibility(true);
    activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, { series: hoverSeries });
    chart.timeScale().fitContent();
    unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
  }

  function flashTwrModeButton() {
    const twrBtn = document.querySelector('[data-chart-mode="twr"]');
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

  function syncBenchmarkControls() {
    const chips = Array.from(document.querySelectorAll(".benchmark-chip"));
    const isTwr = activeMode === "twr";
    const tokens = PingFinCharts.readTokens();
    const availableKeys = new Set();
    chips.forEach((chip) => {
      const key = chip.dataset.benchmarkKey || "";
      if (key) {
        availableKeys.add(key);
        benchmarkLabels.set(key, chip.dataset.benchmarkLabel || chip.textContent.trim());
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
      if (swatch) swatch.style.backgroundColor = isSelected ? benchmarkColor(idx, tokens) : "";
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
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    activeFetchController = controller;
    const seq = ++requestSeq;
    const fetchOpts = controller ? { signal: controller.signal } : undefined;
    fetch(buildSeriesUrl(baseUrl, activeBenchmarks), fetchOpts)
      .then((res) => {
        if (!res.ok) throw new Error("http " + res.status);
        return res.json();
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
      .catch((err) => {
        if ((err && err.name === "AbortError") || seq !== requestSeq || !container.isConnected) return;
        destroyChart();
        updatePeriodDelta([], "");
        updateRangeTwrPill(null, activeRange);
        updateBenchmarkLegend(null, []);
        syncChartLegend([]);
        updateSummaryVisibility(false);
        PingFinCharts.hideHoverOverlay(container);
        PingFinCharts.renderEmptyState(container, I18N.error);
      });
  }

  function initPerformanceChart() {
    destroyChart();
    const container = document.getElementById("investments-performance-chart");
    if (!container || typeof LightweightCharts === "undefined") return;

    const seriesUrl = container.dataset.seriesUrl;
    if (!seriesUrl) return;

    const rangeButtons = Array.from(document.querySelectorAll("[data-range]"));
    rangeButtons.forEach((btn) => {
      btn.onclick = function () {
        if (btn.disabled) return;
        activeRange = btn.dataset.range || "ALL";
        const allPoints = cachedPayload && cachedPayload.series ? cachedPayload.series : [];
        activeRange = PingFinCharts.syncRangeButtons(rangeButtons, allPoints, activeRange);
        if (cachedPayload) renderChartSeries(container, cachedPayload, activeMode);
      };
    });

    document.querySelectorAll("[data-chart-mode]").forEach((btn) => {
      btn.onclick = function () {
        activeMode = btn.dataset.chartMode || "value";
        syncModeButtons();
        if (cachedPayload) renderChartSeries(container, cachedPayload, activeMode);
      };
    });

    syncModeButtons();

    document.querySelectorAll(".benchmark-chip").forEach((chip) => {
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
    if (!evt.target || evt.target.id !== "investments-workspace") return;
    if (activeFetchController) { activeFetchController.abort(); activeFetchController = null; }
    requestSeq += 1;
    destroyChart();
  });
  document.body.addEventListener("htmx:afterSwap", function (evt) {
    if (evt.target && evt.target.id === "investments-workspace") initPerformanceChart();
  });
})();

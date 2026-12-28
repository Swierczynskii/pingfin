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
  let activeBenchmark = "";
  let activeBenchmarkLabel = "";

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

  function updateBenchmarkLegend(rebasedTwr, rebasedBench) {
    const legendItem = document.getElementById("benchmark-legend-item");
    const legendLabel = document.getElementById("benchmark-legend-label");
    const readout = document.getElementById("benchmark-readout");
    const hasBenchmark =
      activeMode === "twr" &&
      activeBenchmark !== "" &&
      rebasedBench &&
      Array.isArray(rebasedBench.points) &&
      rebasedBench.points.length > 0;

    if (legendItem) {
      legendItem.hidden = !hasBenchmark;
    }
    if (legendLabel && hasBenchmark) {
      legendLabel.textContent = activeBenchmarkLabel || I18N.benchmarkLabel;
    }
    if (readout) {
      if (!hasBenchmark || !rebasedTwr || rebasedTwr.windowTwr === null || rebasedBench.windowTwr === null) {
        readout.hidden = true;
        readout.textContent = "";
        return;
      }
      const benchName = activeBenchmarkLabel || I18N.benchmarkLabel;
      const spread = rebasedTwr.windowTwr - rebasedBench.windowTwr;
      readout.textContent =
        I18N.portfolioTwrLabel + ": " + PingFinCharts.formatSignedPct(rebasedTwr.windowTwr) +
        " · " + benchName + ": " + PingFinCharts.formatSignedPct(rebasedBench.windowTwr) +
        " · " + I18N.spreadShort + ": " + PingFinCharts.formatSignedPct(spread);
      readout.hidden = false;
    }
  }

  function updateSummaryVisibility(hasData) {
    const summary = document.getElementById("investments-chart-summary");
    const defaultRow = document.getElementById("investments-period-default");
    if (!summary) return;
    summary.hidden = !hasData;
    if (defaultRow) defaultRow.hidden = false;
  }

  function buildSeriesUrl(baseUrl, benchmark) {
    if (!benchmark) return baseUrl;
    const sep = baseUrl.indexOf("?") === -1 ? "?" : "&";
    return baseUrl + sep + "benchmark=" + encodeURIComponent(benchmark);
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
      updateBenchmarkLegend(null, null);
      syncChartLegend([]);
      updateSummaryVisibility(false);
      return;
    }

    const rebased = PingFinCharts.rebaseTwrSeries(points, activeRange === "ALL");
    updatePeriodDelta(points, payload.currency);
    updateRangeTwrPill(rebased, activeRange);

    let rebasedBench = null;
    if (mode === "twr" && activeBenchmark && Array.isArray(payload.benchmark_series) && payload.benchmark_series.length > 0) {
      const minTime = points[0].time;
      const maxTime = points[points.length - 1].time;
      const benchFiltered = payload.benchmark_series.filter((pt) => pt.time >= minTime && pt.time <= maxTime);
      rebasedBench = PingFinCharts.rebaseTwrSeries(
        benchFiltered,
        activeRange === "ALL",
        (pt) => pt.value
      );
    }

    const tokens = PingFinCharts.readTokens();
    const chart = PingFinCharts.createChart(container, container.clientHeight || 340, tokens);
    activeChart = chart;

    const pointsByTime = new Map();
    points.forEach((pt) => pointsByTime.set(pt.time, pt));
    const twrByTime = new Map();
    rebased.points.forEach((pt) => twrByTime.set(pt.time, pt.value));
    const benchByTime = new Map();
    if (rebasedBench && rebasedBench.points) {
      rebasedBench.points.forEach((pt) => benchByTime.set(pt.time, pt.value));
    }

    const currency = payload.currency || "";
    const hoverSeries = [];

    if (mode === "twr") {
      syncChartLegend(["twr"]);
      const twrSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: tokens.seriesCeladon,
        lineWidth: 2,
        title: I18N.twrLabel,
        priceFormat: {
          type: "custom",
          formatter: PingFinCharts.formatPercentAxis,
        },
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
      hoverSeries.push({
        label: I18N.portfolioTwrLabel,
        color: tokens.seriesCeladon,
        privacy: false,
        values: twrByTime,
        format: (val) => PingFinCharts.formatSignedPct(val),
        valueClass: (val) => PingFinCharts.deltaClass(val),
      });

      let hasBench = false;
      if (rebasedBench && rebasedBench.points.length > 0) {
        hasBench = true;
        const benchSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: tokens.seriesOchre,
          lineWidth: 2,
          lineStyle: 2,
          title: activeBenchmarkLabel || I18N.benchmarkLabel,
          priceFormat: {
            type: "custom",
            formatter: PingFinCharts.formatPercentAxis,
          },
          priceScaleId: "left",
        });
        benchSeries.setData(rebasedBench.points);
        hoverSeries.push({
          label: activeBenchmarkLabel || I18N.benchmarkLabel,
          color: tokens.seriesOchre,
          privacy: false,
          values: benchByTime,
          format: (val) => PingFinCharts.formatSignedPct(val),
          valueClass: (val) => PingFinCharts.deltaClass(val),
        });
      }
      hoverSeries.push({
        label: I18N.spreadShort,
        color: null,
        privacy: false,
        visible: () => hasBench,
        valueAt: (timeKey) => {
          const twrVal = twrByTime.get(timeKey);
          const benchVal = benchByTime.get(timeKey);
          if (typeof twrVal !== "number" || typeof benchVal !== "number") return null;
          return twrVal - benchVal;
        },
        format: (val) => PingFinCharts.formatSignedPct(val),
        valueClass: (val) => PingFinCharts.deltaClass(val),
      });
    } else {
      syncChartLegend(["value", "cost"]);
      const valSeries = chart.addSeries(LightweightCharts.AreaSeries, {
        lineColor: tokens.seriesIndigo,
        topColor: "rgba(46, 64, 87, 0.16)",
        bottomColor: "rgba(46, 64, 87, 0.01)",
        lineWidth: 2,
        title: I18N.valueLabel.replace("__CCY__", currency),
        priceFormat: {
          type: "custom",
          formatter: PingFinCharts.formatAxisNumber,
        },
        priceScaleId: "left",
      });
      valSeries.setData(
        points.map((pt) => ({ time: pt.time, value: pt.value }))
      );

      const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
        color: tokens.seriesSlate,
        lineWidth: 2,
        lineStyle: 2,
        title: I18N.costLabel.replace("__CCY__", currency),
        priceFormat: {
          type: "custom",
          formatter: PingFinCharts.formatAxisNumber,
        },
        priceScaleId: "left",
      });
      costSeries.setData(
        points.map((pt) => ({ time: pt.time, value: pt.cost_basis }))
      );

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
              parts.push({
                text: "(" + PingFinCharts.formatSignedPct(plPct) + ")",
                privacy: false,
                className: cls,
              });
            }
            return parts;
          },
        }
      );
    }

    updateBenchmarkLegend(rebased, rebasedBench);
    updateSummaryVisibility(true);
    activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, { series: hoverSeries });
    chart.timeScale().fitContent();
    unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
  }

  function syncBenchmarkControls() {
    const controls = document.getElementById("benchmark-controls");
    const selectEl = document.getElementById("investments-benchmark-select");
    const isTwr = activeMode === "twr";
    if (controls) {
      controls.hidden = !isTwr;
    }
    if (selectEl) {
      selectEl.disabled = !isTwr;
    }
  }

  function syncModeButtons() {
    const modeButtons = document.querySelectorAll("[data-chart-mode]");
    modeButtons.forEach((b) => {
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
    fetch(buildSeriesUrl(baseUrl, activeBenchmark), fetchOpts)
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
        updateBenchmarkLegend(null, null);
        syncChartLegend([]);
        updateSummaryVisibility(false);
        PingFinCharts.hideHoverOverlay(container);
        PingFinCharts.renderEmptyState(container, I18N.error);
      });
  }

  let cachedBenchmarkOptions = null;

  function populateBenchmarkOptions(selectEl, options) {
    if (!selectEl || !Array.isArray(options)) return;
    const existing = new Set(Array.from(selectEl.options).map((o) => o.value));
    for (const opt of options) {
      if (!opt || !opt.key || existing.has(opt.key)) continue;
      const el = document.createElement("option");
      el.value = opt.key;
      el.textContent = opt.label || opt.ticker || opt.key;
      selectEl.appendChild(el);
      existing.add(opt.key);
    }
    if (activeBenchmark && existing.has(activeBenchmark)) {
      selectEl.value = activeBenchmark;
    } else if (activeBenchmark && !existing.has(activeBenchmark)) {
      activeBenchmark = "";
      activeBenchmarkLabel = "";
    }
  }

  function loadBenchmarkOptions(selectEl) {
    if (!selectEl) return;
    if (cachedBenchmarkOptions !== null) {
      populateBenchmarkOptions(selectEl, cachedBenchmarkOptions);
      return;
    }
    const url = selectEl.dataset.benchmarksUrl;
    if (!url) return;
    fetch(url)
      .then((res) => res.json())
      .then((data) => {
        cachedBenchmarkOptions = Array.isArray(data && data.benchmarks) ? data.benchmarks : [];
        populateBenchmarkOptions(selectEl, cachedBenchmarkOptions);
      })
      .catch(() => {});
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
        if (cachedPayload) {
          renderChartSeries(container, cachedPayload, activeMode);
        }
      };
    });

    const modeButtons = document.querySelectorAll("[data-chart-mode]");
    modeButtons.forEach((btn) => {
      const isActive = btn.dataset.chartMode === activeMode;
      btn.classList.toggle("is-active", isActive);
      btn.setAttribute("aria-pressed", isActive ? "true" : "false");
      btn.onclick = function () {
        activeMode = btn.dataset.chartMode || "value";
        syncModeButtons();
        if (cachedPayload) {
          renderChartSeries(container, cachedPayload, activeMode);
        }
      };
    });

    syncModeButtons();

    const benchSelect = document.getElementById("investments-benchmark-select");
    if (benchSelect) {
      if (activeBenchmark && Array.from(benchSelect.options).some((o) => o.value === activeBenchmark)) {
        benchSelect.value = activeBenchmark;
      }
      loadBenchmarkOptions(benchSelect);
      benchSelect.onchange = function () {
        if (activeMode !== "twr") {
          syncBenchmarkControls();
          return;
        }
        activeBenchmark = benchSelect.value || "";
        const selectedOpt = benchSelect.options[benchSelect.selectedIndex];
        activeBenchmarkLabel = activeBenchmark && selectedOpt ? selectedOpt.textContent.trim() : "";
        loadAndRender(container, seriesUrl, rangeButtons);
      };
    }

    loadAndRender(container, seriesUrl, rangeButtons);
  }

  document.addEventListener("DOMContentLoaded", initPerformanceChart);
  document.body.addEventListener("htmx:beforeSwap", function (evt) {
    if (evt.target && evt.target.id === "investments-workspace") {
      if (activeFetchController) {
        activeFetchController.abort();
        activeFetchController = null;
      }
      requestSeq += 1;
      destroyChart();
    }
  });
  document.body.addEventListener("htmx:afterSwap", function (evt) {
    if (evt.target && evt.target.id === "investments-workspace") {
      initPerformanceChart();
    }
  });
})();

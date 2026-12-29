(() => {
  // internal/web/frontend/bond-detail.ts
  var I18N = PingFinCharts.readI18n("bond-detail-i18n");
  var activeChart = null;
  var activeOverlay = null;
  var unbindResize = null;
  var activeRange = "ALL";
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
  function pointMap(points) {
    const map = new Map;
    (points || []).forEach((pt) => {
      if (pt && typeof pt.value === "number" && Number.isFinite(pt.value)) {
        map.set(pt.time, pt.value);
      }
    });
    return map;
  }
  function renderBondChart(container, data, tokens) {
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
      priceScaleId: "left"
    });
    netSeries.setData(netPoints);
    const grossSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesIndigo,
      lineWidth: 1,
      lineStyle: 2,
      title: I18N.gross || "",
      priceScaleId: "left"
    });
    grossSeries.setData(grossPoints);
    const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesSlate,
      lineWidth: 1,
      lineStyle: 1,
      title: I18N.cost || "",
      priceScaleId: "left"
    });
    costSeries.setData(costPoints);
    activeOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
      series: [
        {
          label: I18N.net || "",
          color: tokens.seriesCeladon,
          privacy: true,
          values: pointMap(netPoints),
          format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN")
        },
        {
          label: I18N.gross || "",
          color: tokens.seriesIndigo,
          privacy: true,
          values: pointMap(grossPoints),
          format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN")
        },
        {
          label: I18N.cost || "",
          color: tokens.seriesSlate,
          privacy: true,
          values: pointMap(costPoints),
          format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN")
        }
      ]
    });
    chart.timeScale().fitContent();
    activeChart = chart;
    unbindResize = PingFinCharts.bindResize(() => [{ chart: activeChart, container }]);
  }
  function initBondChart() {
    const container = document.getElementById("bond-value-chart");
    if (!container || typeof LightweightCharts === "undefined")
      return;
    const seriesUrl = container.dataset.seriesUrl;
    if (!seriesUrl)
      return;
    const tokens = PingFinCharts.readTokens();
    fetch(seriesUrl).then((res) => res.json()).then((data) => {
      const rangeButtons = Array.from(document.querySelectorAll("[data-bond-detail-range]"));
      activeRange = PingFinCharts.syncRangeButtons(rangeButtons, data.net_value || [], activeRange);
      renderBondChart(container, data, tokens);
      rangeButtons.forEach((btn) => {
        btn.onclick = function() {
          if (btn.disabled)
            return;
          activeRange = btn.dataset.range || "ALL";
          activeRange = PingFinCharts.syncRangeButtons(rangeButtons, data.net_value || [], activeRange);
          renderBondChart(container, data, tokens);
        };
      });
    }).catch(() => {
      destroyChart();
      PingFinCharts.hideHoverOverlay(container);
      container.innerHTML = '<div class="empty-state">' + (I18N.error || "") + "</div>";
    });
  }
  document.addEventListener("DOMContentLoaded", initBondChart);
  document.body.addEventListener("htmx:afterSwap", function(evt) {
    const target = evt.target;
    if (target && target.id === "bond-detail-content") {
      initBondChart();
    }
  });
})();

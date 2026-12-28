(function () {
  const I18N = PingFinCharts.readI18n("bond-detail-i18n");
  const COLORS = {
    net: "#2a6f5b",
    gross: "#435b7c",
    cost: "#9a8f82",
  };

  function pointMap(points) {
    const map = new Map();
    (points || []).forEach((pt) => {
      if (pt && typeof pt.value === "number" && Number.isFinite(pt.value)) {
        map.set(pt.time, pt.value);
      }
    });
    return map;
  }

  function initBondChart() {
    const container = document.getElementById("bond-value-chart");
    if (!container || typeof LightweightCharts === "undefined") return;

    const seriesUrl = container.dataset.seriesUrl;
    fetch(seriesUrl)
      .then((res) => res.json())
      .then((data) => {
        PingFinCharts.hideHoverOverlay(container);
        if (!data.net_value || data.net_value.length === 0) {
          container.innerHTML = '<div class="empty-state">' + I18N.empty + '</div>';
          return;
        }
        const chart = PingFinCharts.createChart(container, 300);

        const netSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: COLORS.net,
          lineWidth: 2,
          title: I18N.net,
          priceScaleId: "left",
        });
        netSeries.setData(data.net_value);

        const grossSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: COLORS.gross,
          lineWidth: 1,
          lineStyle: 2,
          title: I18N.gross,
          priceScaleId: "left",
        });
        grossSeries.setData(data.gross_value || []);

        const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
          color: COLORS.cost,
          lineWidth: 1,
          lineStyle: 1,
          title: I18N.cost,
          priceScaleId: "left",
        });
        costSeries.setData(data.cost_basis || []);

        PingFinCharts.bindHoverOverlay(chart, container, {
          series: [
            {
              label: I18N.net,
              color: COLORS.net,
              privacy: true,
              values: pointMap(data.net_value),
              format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN"),
            },
            {
              label: I18N.gross,
              color: COLORS.gross,
              privacy: true,
              values: pointMap(data.gross_value),
              format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN"),
            },
            {
              label: I18N.cost,
              color: COLORS.cost,
              privacy: true,
              values: pointMap(data.cost_basis),
              format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN"),
            },
          ],
        });

        chart.timeScale().fitContent();
        PingFinCharts.bindResize(() => [{ chart, container }]);
      })
      .catch(() => {
        PingFinCharts.hideHoverOverlay(container);
        container.innerHTML = '<div class="empty-state">' + I18N.error + '</div>';
      });
  }

  document.addEventListener("DOMContentLoaded", initBondChart);
})();

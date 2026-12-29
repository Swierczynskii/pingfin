(function () {
  const I18N = PingFinCharts.readI18n("bonds-overview-i18n");
  let activePortfolioChart = null;
  let activePortfolioOverlay = null;
  let activeCpiChart = null;
  let activeCpiOverlay = null;
  let unbindResize = null;
  let activePortfolioRange = "ALL";
  let activeCpiRange = "ALL";

  function destroyCharts() {
    if (activePortfolioOverlay) {
      activePortfolioOverlay.hide();
      activePortfolioOverlay = null;
    }
    if (activeCpiOverlay) {
      activeCpiOverlay.hide();
      activeCpiOverlay = null;
    }
    if (activePortfolioChart) {
      activePortfolioChart.remove();
      activePortfolioChart = null;
    }
    if (activeCpiChart) {
      activeCpiChart.remove();
      activeCpiChart = null;
    }
    if (unbindResize) {
      unbindResize();
      unbindResize = null;
    }
  }

  function seriesMap(series, read) {
    const map = new Map();
    (series || []).forEach((pt) => {
      const val = read(pt);
      if (typeof val === "number" && Number.isFinite(val)) {
        map.set(pt.time, val);
      }
    });
    return map;
  }

  function renderPortfolioChart(container, series, tokens) {
    container.innerHTML = "";
    PingFinCharts.hideHoverOverlay(container);
    activePortfolioOverlay = null;
    if (!series || series.length === 0) {
      container.innerHTML = '<div class="empty-state">' + I18N.portfolioEmpty + "</div>";
      return null;
    }
    const chart = PingFinCharts.createChart(container, 300, tokens);
    const netSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesIndigo,
      lineWidth: 2,
      title: I18N.netLabel,
      priceScaleId: "left",
    });
    netSeries.setData(series.map((pt) => ({ time: pt.time, value: pt.net_value })));
    const costSeries = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesSlate,
      lineWidth: 1,
      lineStyle: 2,
      title: I18N.costLabel,
      priceScaleId: "left",
    });
    costSeries.setData(series.map((pt) => ({ time: pt.time, value: pt.cost_basis })));
    activePortfolioOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
      series: [
        {
          label: I18N.netLabel,
          color: tokens.seriesIndigo,
          privacy: true,
          values: seriesMap(series, (pt) => pt.net_value),
          format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN"),
        },
        {
          label: I18N.costLabel,
          color: tokens.seriesSlate,
          privacy: true,
          values: seriesMap(series, (pt) => pt.cost_basis),
          format: (val) => PingFinCharts.formatCurrencyValue(val, "PLN"),
        },
      ],
    });
    chart.timeScale().fitContent();
    return chart;
  }

  function renderCpiChart(container, cpiSeries, tokens) {
    container.innerHTML = "";
    PingFinCharts.hideHoverOverlay(container);
    activeCpiOverlay = null;
    if (!cpiSeries || cpiSeries.length === 0) {
      container.innerHTML = '<div class="empty-state">' + I18N.cpiEmpty + "</div>";
      return null;
    }
    const chart = PingFinCharts.createChart(container, 220, tokens);
    const cpiLine = chart.addSeries(LightweightCharts.LineSeries, {
      color: tokens.seriesOchre,
      lineWidth: 2,
      title: I18N.cpiLabel,
      priceScaleId: "left",
    });
    cpiLine.setData(cpiSeries.map((pt) => ({ time: pt.time, value: pt.value })));
    activeCpiOverlay = PingFinCharts.bindHoverOverlay(chart, container, {
      series: [
        {
          label: I18N.cpiLabel,
          color: tokens.seriesOchre,
          privacy: false,
          values: seriesMap(cpiSeries, (pt) => pt.value),
          format: (val) => PingFinCharts.formatSignedPct(val),
        },
      ],
    });
    chart.timeScale().fitContent();
    return chart;
  }

  function cpiCutoffForRange(cpiSeries, rangeKey, firstBondDate) {
    if (rangeKey === "SINCE_FIRST_BOND") {
      return firstBondDate ? firstBondDate.slice(0, 7) + "-01" : null;
    }
    return PingFinCharts.rangeCutoffIso(cpiSeries[cpiSeries.length - 1].time, rangeKey);
  }

  function filterCpiSeriesByRange(cpiSeries, rangeKey, firstBondDate) {
    if (!cpiSeries || cpiSeries.length === 0) return [];
    const cutoffIso = cpiCutoffForRange(cpiSeries, rangeKey, firstBondDate);
    if (!cutoffIso) return cpiSeries;
    const inside = cpiSeries.filter((pt) => pt.time >= cutoffIso);
    const before = cpiSeries.filter((pt) => pt.time < cutoffIso);
    if (inside.length < 2 && before.length > 0) {
      inside.unshift(...before.slice(-(2 - inside.length)));
    }
    return inside.length > 0 ? inside : cpiSeries.slice(-2);
  }

  function applyCpiRange(cpiContainer, payload, tokens) {
    if (!cpiContainer) return;
    if (activeCpiRange === "SINCE_FIRST_BOND" && !payload.first_bond_date) {
      activeCpiRange = "ALL";
    }
    if (activeCpiOverlay) {
      activeCpiOverlay.hide();
      activeCpiOverlay = null;
    }
    if (activeCpiChart) {
      activeCpiChart.remove();
      activeCpiChart = null;
    }
    const series = filterCpiSeriesByRange(
      payload.cpi_series || [],
      activeCpiRange,
      payload.first_bond_date || ""
    );
    activeCpiChart = renderCpiChart(cpiContainer, series, tokens);
  }

  function applyPortfolioRange(portfolioContainer, fullSeries, tokens) {
    if (!portfolioContainer) return;
    if (activePortfolioOverlay) {
      activePortfolioOverlay.hide();
      activePortfolioOverlay = null;
    }
    if (activePortfolioChart) {
      activePortfolioChart.remove();
      activePortfolioChart = null;
    }
    const filtered = PingFinCharts.filterByRange(fullSeries, activePortfolioRange);
    activePortfolioChart = renderPortfolioChart(portfolioContainer, filtered, tokens);
  }

  function syncCpiRangeButtons(buttons, hasFirstBond) {
    buttons.forEach((btn) => {
      const isSinceFirstBond = btn.dataset.cpiRange === "SINCE_FIRST_BOND";
      if (isSinceFirstBond) {
        btn.disabled = !hasFirstBond;
        btn.setAttribute("aria-disabled", hasFirstBond ? "false" : "true");
        if (hasFirstBond) {
          btn.removeAttribute("title");
        } else {
          btn.title = I18N.sinceFirstBondDisabled;
        }
      }
      const active = btn.dataset.cpiRange === activeCpiRange;
      btn.classList.toggle("is-active", active);
      btn.setAttribute("aria-pressed", active ? "true" : "false");
    });
  }

  function initBondsCharts() {
    const portfolioContainer = document.getElementById("bonds-portfolio-chart");
    const cpiContainer = document.getElementById("bonds-cpi-chart");
    if (!portfolioContainer || typeof LightweightCharts === "undefined") return;
    const seriesUrl = portfolioContainer.dataset.seriesUrl;
    if (!seriesUrl) return;
    destroyCharts();
    const tokens = PingFinCharts.readTokens();
    fetch(seriesUrl)
      .then((res) => res.json())
      .then((payload) => {
        const portfolioSeries = payload.series || [];
        const portfolioRangeButtons = Array.from(
          document.querySelectorAll("[data-bonds-range]")
        );
        activePortfolioRange = PingFinCharts.syncRangeButtons(
          portfolioRangeButtons,
          portfolioSeries,
          activePortfolioRange
        );
        applyPortfolioRange(portfolioContainer, portfolioSeries, tokens);
        portfolioRangeButtons.forEach((btn) => {
          btn.onclick = function () {
            if (btn.disabled) return;
            activePortfolioRange = btn.dataset.range || "ALL";
            activePortfolioRange = PingFinCharts.syncRangeButtons(
              portfolioRangeButtons,
              portfolioSeries,
              activePortfolioRange
            );
            applyPortfolioRange(portfolioContainer, portfolioSeries, tokens);
          };
        });
        const hasFirstBond = Boolean(payload.first_bond_date);
        const cpiRangeButtons = Array.from(
          document.querySelectorAll("[data-cpi-range]")
        );
        applyCpiRange(cpiContainer, payload, tokens);
        syncCpiRangeButtons(cpiRangeButtons, hasFirstBond);
        cpiRangeButtons.forEach((btn) => {
          btn.onclick = function () {
            if (btn.disabled) return;
            activeCpiRange = btn.dataset.cpiRange || "ALL";
            syncCpiRangeButtons(cpiRangeButtons, hasFirstBond);
            applyCpiRange(cpiContainer, payload, tokens);
          };
        });
        unbindResize = PingFinCharts.bindResize(() => [
          { chart: activePortfolioChart, container: portfolioContainer },
          { chart: activeCpiChart, container: cpiContainer },
        ]);
      })
      .catch(() => {
        destroyCharts();
        PingFinCharts.hideHoverOverlay(portfolioContainer);
        portfolioContainer.innerHTML = '<div class="empty-state">' + I18N.error + "</div>";
        if (cpiContainer) {
          PingFinCharts.hideHoverOverlay(cpiContainer);
          cpiContainer.innerHTML = '<div class="empty-state">' + I18N.error + "</div>";
        }
      });
  }

  document.addEventListener("DOMContentLoaded", initBondsCharts);
  document.body.addEventListener("htmx:afterSwap", function (evt) {
    if (evt.target && evt.target.id === "bonds-overview-content") {
      initBondsCharts();
    }
  });
})();

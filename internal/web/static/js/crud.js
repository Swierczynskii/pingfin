(function () {
  var CASH_ONLY_TX_TYPES = {
    DEPOSIT: true,
    WITHDRAWAL: true,
    FEE: true,
    INTEREST: true,
  };

  function syncBondMarginFields(root) {
    var scope = root || document;
    scope.querySelectorAll("[data-bond-series-select]").forEach(function (select) {
      var form = select.closest("form");
      if (!form) return;
      var marginField = form.querySelector("[data-bond-margin-field]");
      if (!marginField) return;
      var isEdo = select.value === "EDO";
      marginField.hidden = !isEdo;
      var input = marginField.querySelector("input");
      if (input) {
        input.disabled = !isEdo;
      }
    });
  }

  function syncTransactionForm(root) {
    var scope = root || document;
    scope.querySelectorAll("[data-tx-form]").forEach(function (form) {
      var typeSelect = form.querySelector("[data-tx-type-select]");
      if (!typeSelect) return;
      var txType = (typeSelect.value || "").toUpperCase();
      var isCashOnly = Boolean(CASH_ONLY_TX_TYPES[txType]);
      form.querySelectorAll("[data-tx-trade-field]").forEach(function (field) {
        field.hidden = isCashOnly;
        field.querySelectorAll("input, select").forEach(function (ctrl) {
          ctrl.disabled = isCashOnly;
        });
      });
    });
  }

  function parseDecimalInput(raw) {
    if (typeof raw !== "string") return NaN;
    var cleaned = raw.trim().replace(/\s+/g, "").replace(",", ".");
    if (!cleaned) return NaN;
    return Number(cleaned);
  }

  function updateGrossAmount(form) {
    if (!form || form.hasAttribute("data-crud-editing-form")) return;
    var grossInput = form.querySelector("[data-tx-gross]");
    var qtyInput = form.querySelector("[data-tx-quantity]");
    var priceInput = form.querySelector("[data-tx-price]");
    if (!grossInput || !qtyInput || !priceInput) return;
    if (grossInput.dataset.userEdited === "1") return;
    if (qtyInput.disabled || priceInput.disabled) return;
    var qty = parseDecimalInput(qtyInput.value);
    var price = parseDecimalInput(priceInput.value);
    if (!Number.isFinite(qty) || !Number.isFinite(price)) return;
    var gross = qty * price;
    if (Number.isFinite(gross)) {
      grossInput.value = gross.toFixed(2);
    }
  }

  document.body.addEventListener("input", function (evt) {
    if (!evt.target) return;
    if (evt.target.matches("[data-currency-input]") || evt.target.matches("[data-tx-gross]")) {
      evt.target.dataset.userEdited = "1";
    }
    if (evt.target.matches("[data-tx-quantity], [data-tx-price]")) {
      updateGrossAmount(evt.target.closest("[data-tx-form]"));
    }
  });

  document.body.addEventListener("change", function (evt) {
    if (!evt.target) return;
    if (evt.target.matches("[data-auto-submit]")) {
      var filterForm = evt.target.closest("[data-crud-filter-form]");
      if (filterForm) {
        if (typeof filterForm.requestSubmit === "function") {
          filterForm.requestSubmit();
        } else {
          filterForm.submit();
        }
      }
      return;
    }
    if (evt.target.matches("[data-bond-series-select]")) {
      syncBondMarginFields(evt.target.closest("form") || document);
    }
    if (evt.target.matches("[data-tx-type-select]")) {
      syncTransactionForm(evt.target.closest("form") || document);
    }
    if (evt.target.matches("[data-sync-currency]")) {
      var targetSel = evt.target.getAttribute("data-sync-currency");
      var opt = evt.target.options[evt.target.selectedIndex];
      var ccy = opt ? opt.getAttribute("data-currency") : "";
      var form = evt.target.closest("form");
      if (ccy && targetSel && form && !form.hasAttribute("data-crud-editing-form")) {
        var input = form.querySelector(targetSel);
        if (input && input.dataset.userEdited !== "1") {
          input.value = ccy;
        }
      }
    }
  });

  document.body.addEventListener("click", function (evt) {
    var instrumentPrefillBtn = evt.target && evt.target.closest ? evt.target.closest("[data-prefill-instrument]") : null;
    if (instrumentPrefillBtn) {
      var instrumentForm = instrumentPrefillBtn.closest("form");
      if (instrumentForm) {
        var instrumentFields = {
          "data-prefill-ticker": "ticker",
          "data-prefill-name": "name",
          "data-prefill-exchange-mic": "exchange_mic",
          "data-prefill-asset-class": "asset_class",
          "data-prefill-currency": "currency",
          "data-prefill-quantity-unit": "quantity_unit",
          "data-prefill-yfinance-symbol": "yfinance_symbol",
          "data-prefill-preferred-provider": "preferred_provider",
        };
        Object.keys(instrumentFields).forEach(function (attr) {
          var value = instrumentPrefillBtn.getAttribute(attr);
          if (value === null) return;
          var control = instrumentForm.elements.namedItem(instrumentFields[attr]);
          if (control) {
            control.value = value;
          }
        });
      }
      return;
    }
    var prefillBtn = evt.target && evt.target.closest ? evt.target.closest("[data-prefill-cpi]") : null;
    if (prefillBtn) {
      var ym = prefillBtn.getAttribute("data-prefill-cpi");
      var panel = document.getElementById("bond-cpi-panel");
      if (panel) {
        panel.open = true;
      }
      var monthInput = document.getElementById("crud-cpi-month");
      var yoyInput = document.getElementById("crud-cpi-yoy");
      if (monthInput && ym) {
        monthInput.value = ym;
      }
      var section = document.getElementById("cpi-overrides");
      if (section && section.scrollIntoView) {
        section.scrollIntoView({ behavior: "smooth", block: "start" });
      }
      if (yoyInput) {
        yoyInput.focus();
      }
      return;
    }
    var openLink = evt.target && evt.target.closest ? evt.target.closest("[data-open-panel]") : null;
    if (openLink) {
      var panelId = openLink.getAttribute("data-open-panel");
      var targetPanel = panelId ? document.getElementById(panelId) : null;
      if (targetPanel) {
        targetPanel.open = true;
      }
    }
  });

  document.body.addEventListener("htmx:afterSwap", function (evt) {
    var root = evt.detail.elt || document;
    syncBondMarginFields(root);
    syncTransactionForm(root);
    var editingPanel = root.querySelector ? root.querySelector("[data-crud-editing]") : null;
    if (editingPanel && editingPanel.scrollIntoView) {
      var rect = editingPanel.getBoundingClientRect();
      if (rect.top < 0 || rect.top > window.innerHeight * 0.6) {
        editingPanel.scrollIntoView({ behavior: "smooth", block: "start" });
      }
    }
  });

  function init() {
    syncBondMarginFields(document);
    syncTransactionForm(document);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();

(function () {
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

  document.body.addEventListener("input", function (evt) {
    if (evt.target && evt.target.matches("[data-currency-input]")) {
      evt.target.dataset.userEdited = "1";
    }
  });

  document.body.addEventListener("change", function (evt) {
    if (evt.target && evt.target.matches("[data-bond-series-select]")) {
      syncBondMarginFields(evt.target.closest("form") || document);
    }
    if (evt.target && evt.target.matches("[data-sync-currency]")) {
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
    var editingPanel = root.querySelector ? root.querySelector("[data-crud-editing]") : null;
    if (editingPanel && editingPanel.scrollIntoView) {
      var rect = editingPanel.getBoundingClientRect();
      if (rect.top < 0 || rect.top > window.innerHeight * 0.6) {
        editingPanel.scrollIntoView({ behavior: "smooth", block: "start" });
      }
    }
  });

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () {
      syncBondMarginFields(document);
    });
  } else {
    syncBondMarginFields(document);
  }
})();

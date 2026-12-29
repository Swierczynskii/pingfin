const CASH_ONLY_TX_TYPES: Record<string, boolean> = {
  DEPOSIT: true,
  WITHDRAWAL: true,
  FEE: true,
  INTEREST: true,
};

function syncBondMarginFields(root?: ParentNode | null): void {
  const scope = root || document;
  scope.querySelectorAll<HTMLSelectElement>("[data-bond-series-select]").forEach(function (select) {
    const form = select.closest("form");
    if (!form) return;
    const marginField = form.querySelector<HTMLElement>("[data-bond-margin-field]");
    if (!marginField) return;
    const isEdo = select.value === "EDO";
    marginField.hidden = !isEdo;
    const input = marginField.querySelector<HTMLInputElement>("input");
    if (input) {
      input.disabled = !isEdo;
    }
  });
}

function syncTransactionForm(root?: ParentNode | null): void {
  const scope = root || document;
  scope.querySelectorAll<HTMLElement>("[data-tx-form]").forEach(function (form) {
    const typeSelect = form.querySelector<HTMLSelectElement>("[data-tx-type-select]");
    if (!typeSelect) return;
    const txType = (typeSelect.value || "").toUpperCase();
    const isCashOnly = Boolean(CASH_ONLY_TX_TYPES[txType]);
    form.querySelectorAll<HTMLElement>("[data-tx-trade-field]").forEach(function (field) {
      field.hidden = isCashOnly;
      field
        .querySelectorAll<HTMLInputElement | HTMLSelectElement>("input, select")
        .forEach(function (ctrl) {
          ctrl.disabled = isCashOnly;
        });
    });
  });
}

function parseDecimalInput(raw: string): number {
  if (typeof raw !== "string") return NaN;
  const cleaned = raw.trim().replace(/\s+/g, "").replace(",", ".");
  if (!cleaned) return NaN;
  return Number(cleaned);
}

function updateGrossAmount(form: Element | null): void {
  if (!form || form.hasAttribute("data-crud-editing-form")) return;
  const grossInput = form.querySelector<HTMLInputElement>("[data-tx-gross]");
  const qtyInput = form.querySelector<HTMLInputElement>("[data-tx-quantity]");
  const priceInput = form.querySelector<HTMLInputElement>("[data-tx-price]");
  if (!grossInput || !qtyInput || !priceInput) return;
  if (grossInput.dataset.userEdited === "1") return;
  if (qtyInput.disabled || priceInput.disabled) return;
  const qty = parseDecimalInput(qtyInput.value);
  const price = parseDecimalInput(priceInput.value);
  if (!Number.isFinite(qty) || !Number.isFinite(price)) return;
  const gross = qty * price;
  if (Number.isFinite(gross)) {
    grossInput.value = gross.toFixed(2);
  }
}

document.body.addEventListener("input", function (evt) {
  const target = evt.target;
  if (!(target instanceof HTMLElement)) return;
  if (target.matches("[data-currency-input]") || target.matches("[data-tx-gross]")) {
    target.dataset.userEdited = "1";
  }
  if (target.matches("[data-tx-quantity], [data-tx-price]")) {
    updateGrossAmount(target.closest("[data-tx-form]"));
  }
});

document.body.addEventListener("change", function (evt) {
  const target = evt.target;
  if (!(target instanceof HTMLElement)) return;
  if (target.matches("[data-auto-submit]")) {
    const filterForm = target.closest<HTMLFormElement>("[data-crud-filter-form]");
    if (filterForm) {
      if (typeof filterForm.requestSubmit === "function") {
        filterForm.requestSubmit();
      } else {
        filterForm.submit();
      }
    }
    return;
  }
  if (target.matches("[data-bond-series-select]")) {
    syncBondMarginFields(target.closest("form") || document);
  }
  if (target.matches("[data-tx-type-select]")) {
    syncTransactionForm(target.closest("form") || document);
  }
  if (target.matches("[data-sync-currency]") && target instanceof HTMLSelectElement) {
    const targetSel = target.getAttribute("data-sync-currency");
    const opt = target.options[target.selectedIndex];
    const ccy = opt ? opt.getAttribute("data-currency") : "";
    const form = target.closest("form");
    if (ccy && targetSel && form && !form.hasAttribute("data-crud-editing-form")) {
      const input = form.querySelector<HTMLInputElement>(targetSel);
      if (input && input.dataset.userEdited !== "1") {
        input.value = ccy;
      }
    }
  }
});

document.body.addEventListener("click", function (evt) {
  const target = evt.target instanceof Element ? evt.target : null;
  const instrumentPrefillBtn = target ? target.closest("[data-prefill-instrument]") : null;
  if (instrumentPrefillBtn) {
    const instrumentForm = instrumentPrefillBtn.closest("form");
    if (instrumentForm) {
      const instrumentFields: Record<string, string> = {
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
        const value = instrumentPrefillBtn.getAttribute(attr);
        const fieldName = instrumentFields[attr];
        if (value === null || !fieldName) return;
        const control = instrumentForm.elements.namedItem(fieldName);
        if (
          control instanceof HTMLInputElement ||
          control instanceof HTMLSelectElement ||
          control instanceof HTMLTextAreaElement
        ) {
          control.value = value;
        }
      });
    }
    return;
  }
  const prefillBtn = target ? target.closest("[data-prefill-cpi]") : null;
  if (prefillBtn) {
    const ym = prefillBtn.getAttribute("data-prefill-cpi");
    const panel = document.getElementById("bond-cpi-panel") as HTMLDetailsElement | null;
    if (panel) {
      panel.open = true;
    }
    const monthInput = document.getElementById("crud-cpi-month") as HTMLInputElement | null;
    const yoyInput = document.getElementById("crud-cpi-yoy") as HTMLInputElement | null;
    if (monthInput && ym) {
      monthInput.value = ym;
    }
    const section = document.getElementById("cpi-overrides");
    if (section && section.scrollIntoView) {
      section.scrollIntoView({ behavior: "smooth", block: "start" });
    }
    if (yoyInput) {
      yoyInput.focus();
    }
    return;
  }
  const openLink = target ? target.closest("[data-open-panel]") : null;
  if (openLink) {
    const panelId = openLink.getAttribute("data-open-panel");
    const targetPanel = panelId
      ? (document.getElementById(panelId) as HTMLDetailsElement | null)
      : null;
    if (targetPanel) {
      targetPanel.open = true;
    }
  }
});

document.body.addEventListener("htmx:afterSwap", function (evt) {
  const root: ParentNode = (evt.detail && evt.detail.elt) || document;
  syncBondMarginFields(root);
  syncTransactionForm(root);
  const editingPanel = root.querySelector ? root.querySelector<HTMLElement>("[data-crud-editing]") : null;
  if (editingPanel && editingPanel.scrollIntoView) {
    const rect = editingPanel.getBoundingClientRect();
    if (rect.top < 0 || rect.top > window.innerHeight * 0.6) {
      editingPanel.scrollIntoView({ behavior: "smooth", block: "start" });
    }
  }
});

function init(): void {
  syncBondMarginFields(document);
  syncTransactionForm(document);
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}

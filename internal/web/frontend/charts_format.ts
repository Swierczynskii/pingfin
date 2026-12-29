export function deltaClass(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val) || val === 0) return "";
  return val > 0 ? "delta-gain" : "delta-loss";
}

export function formatSignedPct(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "-";
  const rounded = Math.round(val * 100) / 100;
  const normalized = Object.is(rounded, -0) ? 0 : rounded;
  const sign = normalized > 0 ? "+" : "";
  return sign + normalized.toFixed(2) + "%";
}

export function formatGroupedNumber(absVal: number, decimals: number): string {
  const fixed = absVal.toFixed(decimals);
  const parts = fixed.split(".");
  const intPart = parts[0] ?? "0";
  const grouped = intPart.replace(/\B(?=(\d{3})+(?!\d))/g, " ");
  return parts.length > 1 ? grouped + "." + (parts[1] ?? "") : grouped;
}

export function formatCurrencyValue(val: number | null | undefined, currency?: string): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "-";
  const rounded = Math.round(val * 100) / 100;
  const normalized = Object.is(rounded, -0) ? 0 : rounded;
  const sign = normalized < 0 ? "-" : "";
  const str = sign + formatGroupedNumber(Math.abs(normalized), 2);
  return currency ? str + " " + currency : str;
}

export function formatAxisNumber(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "";
  const normalized = Object.is(val, -0) ? 0 : val;
  const abs = Math.abs(normalized);
  const sign = normalized < 0 ? "-" : "";
  if (abs >= 1000000) {
    return sign + (abs / 1000000).toFixed(2).replace(/\.00$/, "") + "M";
  }
  if (abs >= 1000) {
    return sign + formatGroupedNumber(Math.round(abs), 0);
  }
  const rounded = Math.round(normalized * 100) / 100;
  const safe = Object.is(rounded, -0) ? 0 : rounded;
  return safe.toFixed(2);
}

export function formatPercentAxis(val: number | null | undefined): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "";
  const rounded = Math.round(val * 10) / 10;
  const normalized = Object.is(rounded, -0) ? 0 : rounded;
  const sign = normalized > 0 ? "+" : "";
  return sign + normalized.toFixed(1) + "%";
}

export function formatSignedCurrency(val: number | null | undefined, currency?: string): string {
  if (typeof val !== "number" || !Number.isFinite(val)) return "-";
  const rounded = Math.round(val * 100) / 100;
  const normalized = Object.is(rounded, -0) ? 0 : rounded;
  const sign = normalized > 0 ? "+" : normalized < 0 ? "-" : "";
  const absStr = formatGroupedNumber(Math.abs(normalized), 2);
  return currency ? sign + absStr + " " + currency : sign + absStr;
}

export function hexToRgba(hex: string, alpha: number): string {
  if (typeof hex !== "string") return hex;
  const match = hex.trim().match(/^#([0-9a-f]{3}|[0-9a-f]{6})$/i);
  if (!match || !match[1]) return hex;
  let raw = match[1];
  if (raw.length === 3) {
    const c0 = raw.charAt(0);
    const c1 = raw.charAt(1);
    const c2 = raw.charAt(2);
    raw = c0 + c0 + c1 + c1 + c2 + c2;
  }
  const num = parseInt(raw, 16);
  return "rgba(" + ((num >> 16) & 255) + ", " + ((num >> 8) & 255) + ", " + (num & 255) + ", " + alpha + ")";
}

export function renderEmptyState(container: HTMLElement | null, message: string): void {
  if (!container) return;
  container.textContent = "";
  const el = document.createElement("div");
  el.className = "empty-state";
  el.textContent = message;
  container.appendChild(el);
}

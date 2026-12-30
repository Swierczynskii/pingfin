export interface TimePoint {
  time: string;
}

export interface ValuePoint extends TimePoint {
  value: number;
}

export interface DashHistoryPoint extends TimePoint {
  total: number;
  cost_basis?: number;
  cash: number;
  investments: number;
  bonds: number;
  twr_pct?: number | null;
}

export interface DashHistoryPayload {
  currency: string;
  as_of: string;
  cpi_monthly?: Record<string, number> | null;
  series?: DashHistoryPoint[];
}

export interface InvPerformancePoint extends TimePoint {
  value: number;
  cost_basis: number;
  twr_pct: number;
}

export interface InvBenchmarkSeries {
  key: string;
  label?: string;
  ticker?: string;
  points?: ValuePoint[];
}

export interface InvPerformancePayload {
  currency: string;
  as_of: string;
  benchmark?: string;
  series?: InvPerformancePoint[];
  benchmark_series?: ValuePoint[];
  benchmarks?: InvBenchmarkSeries[];
}

export interface InvPositionMarker extends TimePoint {
  type: "BUY" | "SELL" | string;
  price: number;
  quantity: string;
  account: string;
}

export interface InvPositionChartPayload {
  instrument_id: number;
  ticker: string;
  currency: string;
  as_of: string;
  prices?: ValuePoint[];
  markers?: InvPositionMarker[];
  avg_cost?: number | null;
}

export interface BondsPortfolioSeriesPoint extends TimePoint {
  net_value: number;
  gross_value: number;
  cost_basis: number;
  net_profit: number;
}

export interface BondsCpiSeriesPoint extends ValuePoint {
  year_month: string;
}

export interface BondsPortfolioSeriesPayload {
  as_of: string;
  first_bond_date?: string;
  series?: BondsPortfolioSeriesPoint[];
  cpi_series?: BondsCpiSeriesPoint[];
  nbp_rate_series?: ValuePoint[];
}

export interface BondsLotSeriesPayload {
  lot_id: number;
  emission_code: string;
  series_type: string;
  as_of: string;
  net_value?: ValuePoint[];
  gross_value?: ValuePoint[];
  cost_basis?: ValuePoint[];
  net_profit?: ValuePoint[];
}

export interface ChartTokens {
  inkPrimary: string;
  inkSecondary: string;
  inkMuted: string;
  borderSubtle: string;
  borderStrong: string;
  accentPrimary: string;
  seriesIndigo: string;
  seriesIndigo4: string;
  seriesCeladon: string;
  seriesOchre: string;
  seriesOchre3: string;
  seriesTerracotta: string;
  seriesPlum: string;
  seriesPlum3: string;
  seriesSlate: string;
  gain: string;
  loss: string;
}

export interface HoverPart {
  text: string;
  privacy?: boolean;
  className?: string;
}

export interface HoverSeriesDef<T = unknown> {
  label?: string;
  color?: string | null;
  privacy?: boolean;
  values?: ReadonlyMap<string, T>;
  valueAt?: (dateKey: string, param: LwcMouseEventParams) => T | null | undefined;
  visible?: () => boolean;
  format?(raw: T | null | undefined): string;
  valueClass?(raw: T | null | undefined): string;
  parts?(raw: T | null | undefined): HoverPart[];
}

export interface HoverOverlayHandle {
  hide: () => void;
}

export interface HoverOverlayOptions {
  series?: HoverSeriesDef[];
}

export interface ResizeTarget {
  chart: LwcChartApi | null;
  container: HTMLElement | null;
}

export interface RebasedTwrResult {
  points: ValuePoint[];
  windowTwr: number | null;
}

export interface PingFinChartsApi {
  readTokens: () => ChartTokens;
  hexToRgba: (hex: string, alpha: number) => string;
  createChart: (container: HTMLElement, height?: number, tokens?: ChartTokens) => LwcChartApi;
  bindHoverOverlay: (chart: LwcChartApi, container: HTMLElement, options?: HoverOverlayOptions) => HoverOverlayHandle;
  hideHoverOverlay: (container: HTMLElement | null) => void;
  readI18n: <T extends Record<string, string> = Record<string, string>>(id: string) => Partial<T>;
  bindResize: (getTargets: () => ResizeTarget[]) => () => void;
  rangeCutoffIso: (lastIso: string, rangeKey: string) => string | null;
  isRangeAvailable: (series: readonly TimePoint[] | null | undefined, rangeKey: string) => boolean;
  filterByRange: <T extends TimePoint>(series: readonly T[] | null | undefined, rangeKey: string) => T[];
  rebaseTwrSeries: <T extends TimePoint & { twr_pct?: number | null }>(
    points: readonly T[] | null | undefined,
    isAll: boolean,
    getTwrPct?: (pt: T) => number | null | undefined
  ) => RebasedTwrResult;
  syncRangeButtons: (
    buttons: Iterable<HTMLButtonElement>,
    series: readonly TimePoint[] | null | undefined,
    activeRange: string
  ) => string;
  deltaClass: (val: number | null | undefined) => string;
  formatSignedPct: (val: number | null | undefined) => string;
  formatCurrencyValue: (val: number | null | undefined, currency?: string) => string;
  formatAxisNumber: (val: number | null | undefined) => string;
  formatPercentAxis: (val: number | null | undefined) => string;
  formatSignedCurrency: (val: number | null | undefined, currency?: string) => string;
  renderEmptyState: (container: HTMLElement | null, message: string) => void;
}

export interface TablePaginateHandle {
  refresh: (resetPage: boolean) => void;
  getState: () => { page: number; pageSize: number };
}

export interface PingFinTableToolsApi {
  init: (root?: ParentNode | Element | null) => void;
}

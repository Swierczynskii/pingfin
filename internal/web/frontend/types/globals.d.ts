import type {
  PingFinChartsApi,
  PingFinTableToolsApi,
  TablePaginateHandle,
  ValuePoint,
} from "./api";

declare global {
  interface LwcLineStyleEnum {
    readonly Solid: number;
    readonly Dotted: number;
    readonly Dashed: number;
    readonly LargeDashed: number;
    readonly SparseDotted: number;
  }

  interface LwcPriceFormatCustom {
    type: "custom";
    formatter: (priceValue: number) => string;
    minMove?: number;
  }

  interface LwcSeriesBaseOptions {
    priceScaleId?: string;
    lastValueVisible?: boolean;
    priceLineVisible?: boolean;
    title?: string;
    priceFormat?: LwcPriceFormatCustom;
  }

  interface LwcLineSeriesOptions extends LwcSeriesBaseOptions {
    color?: string;
    lineWidth?: number;
    lineStyle?: number;
    lineType?: number;
  }

  interface LwcAreaSeriesOptions extends LwcSeriesBaseOptions {
    lineColor?: string;
    topColor?: string;
    bottomColor?: string;
    lineWidth?: number;
    lineStyle?: number;
  }

  interface LwcPriceLineOptions {
    price: number;
    color?: string;
    lineWidth?: number;
    lineStyle?: number;
    axisLabelVisible?: boolean;
    title?: string;
  }

  interface LwcSeriesMarker {
    time: string;
    position: "aboveBar" | "belowBar" | "inBar";
    color: string;
    shape: "circle" | "square" | "arrowUp" | "arrowDown";
    text?: string;
  }

  interface LwcSeriesApi {
    setData(data: ValuePoint[]): void;
    createPriceLine(options: LwcPriceLineOptions): unknown;
  }

  interface LwcTimeScaleApi {
    fitContent(): void;
  }

  interface LwcMouseEventParams {
    time?: string | number | Record<string, unknown>;
    point?: { x: number; y: number };
  }

  interface LwcChartOptions {
    width?: number;
    height?: number;
    layout?: {
      background?: { type: string; color: string };
      textColor?: string;
      fontFamily?: string;
      fontSize?: number;
      attributionLogo?: boolean;
    };
    grid?: {
      vertLines?: { color: string };
      horzLines?: { color: string };
    };
    crosshair?: {
      vertLine?: {
        color: string;
        width: number;
        style: number;
        labelBackgroundColor: string;
      };
      horzLine?: {
        color: string;
        width: number;
        style: number;
        labelVisible: boolean;
        labelBackgroundColor: string;
      };
    };
    leftPriceScale?: {
      visible: boolean;
      borderVisible?: boolean;
      scaleMargins?: { top: number; bottom: number };
    };
    rightPriceScale?: {
      visible: boolean;
    };
    timeScale?: {
      borderVisible?: boolean;
      rightOffset?: number;
    };
  }

  interface LwcChartApi {
    addSeries(
      definition: unknown,
      options?: LwcLineSeriesOptions | LwcAreaSeriesOptions,
      paneIndex?: number
    ): LwcSeriesApi;
    subscribeCrosshairMove(handler: (param: LwcMouseEventParams) => void): void;
    applyOptions(options: LwcChartOptions): void;
    timeScale(): LwcTimeScaleApi;
    remove(): void;
  }

  interface LightweightChartsGlobal {
    createChart(container: HTMLElement, options?: LwcChartOptions): LwcChartApi;
    createSeriesMarkers?: (series: LwcSeriesApi, markers: LwcSeriesMarker[]) => unknown;
    LineSeries: unknown;
    AreaSeries: unknown;
    LineStyle: LwcLineStyleEnum;
    LineType?: {
      readonly Simple: number;
      readonly WithSteps: number;
      readonly Curved: number;
    };
  }

  const LightweightCharts: LightweightChartsGlobal;
  const PingFinCharts: PingFinChartsApi;
  const PingFinTableTools: PingFinTableToolsApi;

  interface HtmxEventDetail {
    elt?: Element | null;
    target?: Element | null;
  }

  interface HtmxEvent extends CustomEvent<HtmxEventDetail> {
    detail: HtmxEventDetail;
  }

  interface HTMLElementEventMap {
    "htmx:afterSwap": HtmxEvent;
    "htmx:beforeSwap": HtmxEvent;
  }

  interface DocumentEventMap {
    "htmx:afterSwap": HtmxEvent;
    "htmx:beforeSwap": HtmxEvent;
  }

  interface HTMLTableElement {
    _pingfinPaginate?: TablePaginateHandle;
  }

  interface Window {
    PingFinCharts: PingFinChartsApi;
    PingFinTableTools: PingFinTableToolsApi;
    LightweightCharts?: LightweightChartsGlobal;
  }
}

export {};

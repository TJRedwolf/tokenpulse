import * as React from 'react';
import * as echarts from 'echarts/core';
import type { ComposeOption } from 'echarts/core';
import { BarChart, LineChart, PieChart, HeatmapChart } from 'echarts/charts';
import type {
  BarSeriesOption,
  LineSeriesOption,
  PieSeriesOption,
  HeatmapSeriesOption,
} from 'echarts/charts';
import {
  TooltipComponent,
  LegendComponent,
  GridComponent,
  VisualMapComponent,
  CalendarComponent,
} from 'echarts/components';
import type {
  TooltipComponentOption,
  LegendComponentOption,
  GridComponentOption,
  VisualMapComponentOption,
  CalendarComponentOption,
} from 'echarts/components';
import { CanvasRenderer } from 'echarts/renderers';
import { isLayoutTransitioning, subscribeLayoutTransitionEnd } from '@/lib/motion';
import { cn } from '@/lib/utils';

echarts.use([
  BarChart,
  LineChart,
  PieChart,
  HeatmapChart,
  TooltipComponent,
  LegendComponent,
  GridComponent,
  VisualMapComponent,
  CalendarComponent,
  CanvasRenderer,
]);

export type EChartsOption = ComposeOption<
  | BarSeriesOption
  | LineSeriesOption
  | PieSeriesOption
  | HeatmapSeriesOption
  | TooltipComponentOption
  | LegendComponentOption
  | GridComponentOption
  | VisualMapComponentOption
  | CalendarComponentOption
>;

const HTML_ESCAPE_MAP: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

export function escapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (ch) => HTML_ESCAPE_MAP[ch] ?? ch);
}

interface EChartBoxProps {
  option: EChartsOption;
  className?: string;
  height?: number | string;
  onClick?: (params: unknown) => void;
  ariaLabel?: string;
}

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export function EChartBox({ option, className, height = 280, onClick, ariaLabel }: EChartBoxProps) {
  const containerRef = React.useRef<HTMLDivElement | null>(null);
  const chartRef = React.useRef<echarts.ECharts | null>(null);
  const onClickRef = React.useRef(onClick);
  const [reducedMotion, setReducedMotion] = React.useState(prefersReducedMotion);

  React.useEffect(() => {
    onClickRef.current = onClick;
  }, [onClick]);

  React.useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return;
    const mql = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = (e: MediaQueryListEvent) => setReducedMotion(e.matches);
    mql.addEventListener('change', onChange);
    return () => mql.removeEventListener('change', onChange);
  }, []);

  React.useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const existingChart = echarts.getInstanceByDom(el);
    if (existingChart && !existingChart.isDisposed()) {
      existingChart.dispose();
    }
    const chart = echarts.init(el, undefined, { renderer: 'canvas' });
    chartRef.current = chart;

    const handleClick = (params: unknown) => {
      onClickRef.current?.(params);
    };
    chart.on('click', handleClick);

    const handleMouseLeave = () => {
      if (chart.isDisposed()) return;
      chart.dispatchAction({ type: 'hideTip' });
      chart.dispatchAction({ type: 'updateAxisPointer', currTrigger: 'leave' });
    };
    el.addEventListener('mouseleave', handleMouseLeave);

    let rafId: number | null = null;
    let deferredResize = false;

    const scheduleResize = () => {
      if (chart.isDisposed() || rafId !== null) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        if (!chart.isDisposed()) chart.resize();
      });
    };

    const unsubscribeLayoutEnd = subscribeLayoutTransitionEnd(() => {
      if (!deferredResize) return;
      deferredResize = false;
      scheduleResize();
    });

    const ro = typeof ResizeObserver === 'undefined'
      ? null
      : new ResizeObserver(() => {
        if (chart.isDisposed()) return;
        if (isLayoutTransitioning()) {
          deferredResize = true;
          return;
        }
        deferredResize = false;
        scheduleResize();
      });
    ro?.observe(el);

    return () => {
      unsubscribeLayoutEnd();
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
        rafId = null;
      }
      el.removeEventListener('mouseleave', handleMouseLeave);
      ro?.disconnect();
      if (!chart.isDisposed()) {
        chart.off('click', handleClick);
        chart.dispose();
      }
      if (chartRef.current === chart) chartRef.current = null;
    };
  }, []);

  React.useEffect(() => {
    const chart = chartRef.current;
    const el = containerRef.current;
    if (!chart || chart.isDisposed()) return;

    const normalizedOption: EChartsOption = {
      animation: !reducedMotion,
      animationDuration: 320,
      animationEasing: 'cubicOut',
      animationDurationUpdate: 280,
      animationEasingUpdate: 'cubicOut',
      ...option,
      ...(option.tooltip && !Array.isArray(option.tooltip)
        ? {
            tooltip: {
              confine: true,
              transitionDuration: 0,
              hideDelay: 0,
              ...option.tooltip,
            },
          }
        : {}),
    };

    if (chart.isDisposed()) return;
    chart.setOption(normalizedOption, { replaceMerge: ['series', 'yAxis'], lazyUpdate: true });
    if (!chart.isDisposed() && el && !el.matches(':hover')) {
      chart.dispatchAction({ type: 'hideTip' });
    }
  }, [option, reducedMotion]);

  return (
    <div
      ref={containerRef}
      role={ariaLabel ? 'img' : undefined}
      aria-label={ariaLabel}
      className={cn('w-full', className)}
      style={{ height: typeof height === 'number' ? `${height}px` : height }}
    />
  );
}

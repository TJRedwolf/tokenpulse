import type { TooltipComponentOption } from 'echarts/components';

export interface ChartTheme {
  textColor: string;
  titleColor: string;
  splitLineColor: string;
  axisLineColor: string;
  surfaceBg: string;
  tooltipBg: string;
  tooltipBorder: string;
  tooltipText: string;
}

export function getChartTheme(isDark: boolean): ChartTheme {
  return {
    textColor: isDark ? '#a1a1aa' : '#6b7280',
    titleColor: isDark ? '#fafafa' : '#09090b',
    splitLineColor: isDark ? 'rgba(255,255,255,0.07)' : '#e5e7eb',
    axisLineColor: isDark ? 'rgba(255,255,255,0.08)' : 'rgba(0,0,0,0.09)',
    surfaceBg: isDark ? '#111113' : '#ffffff',
    tooltipBg: isDark ? '#111113' : '#ffffff',
    tooltipBorder: isDark ? 'rgba(255,255,255,0.12)' : 'rgba(0,0,0,0.12)',
    tooltipText: isDark ? '#fafafa' : '#09090b',
  };
}

export function getTooltipBase(theme: ChartTheme): TooltipComponentOption {
  return {
    confine: true,
    transitionDuration: 0,
    hideDelay: 0,
    backgroundColor: theme.tooltipBg,
    borderColor: theme.tooltipBorder,
    textStyle: { color: theme.tooltipText, fontSize: 12 },
  };
}

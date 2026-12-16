import type { SemanticColorTokens, ThemeMode } from './tokens.ts';

/**
 * React Native / NativeWind hex and rgba color tokens matching FastBuild's
 * Soft Neutral OKLCH palettes (light and dark), converted to sRGB.
 */

export interface RnTheme {
  readonly mode: ThemeMode;
  readonly colors: SemanticColorTokens;
}

export const rnLightTheme: RnTheme = {
  mode: 'light',
  colors: {
    background: '#f5f5f5',
    foreground: '#0a0a0a',
    panel: '#fcfcfc',
    card: '#ffffff',
    sunken: '#fafafa',
    cardForeground: '#0a0a0a',
    popover: '#ffffff',
    popoverForeground: '#0a0a0a',
    primary: '#201e25',
    primaryForeground: '#fafafa',
    primaryFrom: '#323137',
    primaryTo: '#201e25',
    primaryRing: '#0d0d0d',
    secondary: '#f0f0f0',
    secondaryForeground: '#0a0a0a',
    muted: 'rgba(0, 0, 0, 0.04)',
    mutedForeground: '#737373',
    hover: 'rgba(0, 0, 0, 0.05)',
    accent: '#f0f0f0',
    accentForeground: '#0a0a0a',
    destructive: '#dc3e44',
    destructiveForeground: '#fafafa',
    border: '#e5e5e5',
    input: '#e5e5e5',
    stroke: 'rgba(10, 10, 10, 0.06)',
    ring: '#a1a1a6',
    surface: '#ffffff',
    subtle: 'rgba(0, 0, 0, 0.54)',
    switchOff: '#e4e4e4',
    brand: '#206feb',
    brandForeground: '#fafafa',
    brandStrong: '#1d5fbf',
    brandSubtle: '#e8f1fd',
    success: '#30a46c',
    successStrong: '#1d7339',
    successSubtle: '#e6f5eb',
    warning: '#f5a622',
    warningStrong: '#8f5300',
    warningSubtle: '#fdf2de',
    danger: '#dc3e44',
    dangerStrong: '#b42328',
    dangerSubtle: '#fdecec',
    info: '#206feb',
    infoSubtle: '#e8f1fd',
    sidebar: '#fcfcfc',
    sidebarForeground: '#0a0a0a',
    sidebarBorder: '#e5e5e5',
    tones: {
      gray: { bg: '#f1f1f1', fg: '#525252' },
      blue: { bg: '#e8f1fd', fg: '#1d5fbf' },
      green: { bg: '#e6f5eb', fg: '#1d7339' },
      amber: { bg: '#fdf2de', fg: '#8f5300' },
      pink: { bg: '#fdebf3', fg: '#b01f66' },
      violet: { bg: '#efebfd', fg: '#5537c9' },
      red: { bg: '#fdecec', fg: '#b42328' },
    },
  },
};

export const rnDarkTheme: RnTheme = {
  mode: 'dark',
  colors: {
    background: '#0c0c0c',
    foreground: '#ededed',
    panel: '#121212',
    card: '#191919',
    sunken: '#1f1f1f',
    cardForeground: '#ededed',
    popover: '#191919',
    popoverForeground: '#ededed',
    primary: '#fafafa',
    primaryForeground: '#111111',
    primaryFrom: '#fafafa',
    primaryTo: '#dedee2',
    primaryRing: '#ffffff',
    secondary: '#1f1f1f',
    secondaryForeground: '#ededed',
    muted: 'rgba(255, 255, 255, 0.05)',
    mutedForeground: '#9a9a9a',
    hover: 'rgba(255, 255, 255, 0.08)',
    accent: '#1f1f1f',
    accentForeground: '#ededed',
    destructive: '#ef5a5f',
    destructiveForeground: '#0a0a0a',
    border: '#2a2a2d',
    input: '#2a2a2d',
    stroke: 'rgba(255, 255, 255, 0.07)',
    ring: '#6b6b70',
    surface: '#191919',
    subtle: 'rgba(255, 255, 255, 0.54)',
    switchOff: '#2e2e32',
    brand: '#5b9cff',
    brandForeground: '#0a0a0a',
    brandStrong: '#9cc3ff',
    brandSubtle: 'rgba(29, 95, 191, 0.15)',
    success: '#30a46c',
    successStrong: '#86dba3',
    successSubtle: 'rgba(29, 115, 57, 0.15)',
    warning: '#f5a622',
    warningStrong: '#f4c574',
    warningSubtle: 'rgba(143, 83, 0, 0.15)',
    danger: '#ef5a5f',
    dangerStrong: '#ff9b9b',
    dangerSubtle: 'rgba(180, 35, 40, 0.15)',
    info: '#5b9cff',
    infoSubtle: 'rgba(29, 95, 191, 0.15)',
    sidebar: '#121212',
    sidebarForeground: '#ededed',
    sidebarBorder: '#2a2a2d',
    tones: {
      gray: { bg: 'rgba(255, 255, 255, 0.07)', fg: '#c4c4c4' },
      blue: { bg: 'rgba(29, 95, 191, 0.15)', fg: '#9cc3ff' },
      green: { bg: 'rgba(29, 115, 57, 0.15)', fg: '#86dba3' },
      amber: { bg: 'rgba(143, 83, 0, 0.15)', fg: '#f4c574' },
      pink: { bg: 'rgba(176, 31, 102, 0.15)', fg: '#ffa3cb' },
      violet: { bg: 'rgba(85, 55, 201, 0.15)', fg: '#c0b0ff' },
      red: { bg: 'rgba(180, 35, 40, 0.15)', fg: '#ff9b9b' },
    },
  },
};

export const rnThemes: Readonly<Record<ThemeMode, RnTheme>> = {
  light: rnLightTheme,
  dark: rnDarkTheme,
};

export function getRnTheme(mode: ThemeMode): RnTheme {
  return rnThemes[mode];
}

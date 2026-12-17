/**
 * FastBuild semantic design tokens.
 *
 * The Soft Neutral contract: zero-chroma neutral surfaces layered background < panel < card,
 * Rhine blue brand, a charcoal primary gradient, and seven soft tone pairs, aligned across
 * Web, Admin, Desktop, and Mobile. css/tokens.css carries the same values.
 */

export type ThemeMode = 'light' | 'dark';

export const toneNames = ['gray', 'blue', 'green', 'amber', 'pink', 'violet', 'red'] as const;

export type ToneName = (typeof toneNames)[number];

export interface ToneTokens {
  readonly bg: string;
  readonly fg: string;
}

export interface SemanticColorTokens {
  readonly background: string;
  readonly foreground: string;
  readonly panel: string;
  readonly sunken: string;
  readonly card: string;
  readonly cardForeground: string;
  readonly popover: string;
  readonly popoverForeground: string;
  readonly primary: string;
  readonly primaryForeground: string;
  readonly secondary: string;
  readonly secondaryForeground: string;
  readonly muted: string;
  readonly hover: string;
  readonly stroke: string;
  readonly switchOff: string;
  readonly primaryFrom: string;
  readonly primaryTo: string;
  readonly primaryRing: string;
  readonly mutedForeground: string;
  readonly accent: string;
  readonly accentForeground: string;
  readonly destructive: string;
  readonly destructiveForeground: string;
  readonly border: string;
  readonly input: string;
  readonly ring: string;
  readonly surface: string;
  readonly subtle: string;
  readonly brand: string;
  readonly brandForeground: string;
  readonly brandStrong: string;
  readonly brandSubtle: string;
  readonly success: string;
  readonly successStrong: string;
  readonly successSubtle: string;
  readonly warning: string;
  readonly warningStrong: string;
  readonly warningSubtle: string;
  readonly danger: string;
  readonly dangerStrong: string;
  readonly dangerSubtle: string;
  readonly info: string;
  readonly infoSubtle: string;
  readonly chart1: string;
  readonly chart2: string;
  readonly chart3: string;
  readonly chart4: string;
  readonly chart5: string;
  readonly sidebar: string;
  readonly sidebarForeground: string;
  readonly sidebarBorder: string;
  readonly tones: Readonly<Record<ToneName, ToneTokens>>;
}

/** Soft Neutral light palette (OKLCH). */
export const lightTokens: SemanticColorTokens = {
  background: 'oklch(0.97 0 0)',
  foreground: 'oklch(0.145 0 0)',
  panel: 'oklch(0.991 0 0)',
  card: 'oklch(1 0 0)',
  sunken: 'oklch(0.985 0 0)',
  cardForeground: 'oklch(0.145 0 0)',
  popover: 'oklch(1 0 0)',
  popoverForeground: 'oklch(0.145 0 0)',
  primary: 'oklch(0.24 0.014 298.4)',
  primaryForeground: 'oklch(0.985 0 0)',
  primaryFrom: 'oklch(0.317 0.011 293.4)',
  primaryTo: 'oklch(0.24 0.014 298.4)',
  primaryRing: 'oklch(0.159 0 0)',
  secondary: 'oklch(0.955 0 0)',
  secondaryForeground: 'oklch(0.145 0 0)',
  muted: 'oklch(0 0 0 / 4%)',
  mutedForeground: 'oklch(0.51 0 0)',
  hover: 'oklch(0 0 0 / 5%)',
  accent: 'oklch(0.955 0 0)',
  accentForeground: 'oklch(0.145 0 0)',
  destructive: 'oklch(0.56 0.194 23.4)',
  destructiveForeground: 'oklch(0.985 0 0)',
  border: 'oklch(0.922 0 0)',
  input: 'oklch(0.922 0 0)',
  stroke: 'oklch(0.145 0 0 / 6%)',
  ring: 'oklch(0.58 0.007 286.2)',
  surface: 'oklch(1 0 0)',
  subtle: 'oklch(0 0 0 / 56%)',
  switchOff: 'oklch(0.92 0 0)',
  brand: 'oklch(0.55 0.202 259.7)',
  brandForeground: 'oklch(0.985 0 0)',
  brandStrong: 'oklch(0.501 0.165 258.7)',
  brandSubtle: 'oklch(0.955 0.019 255.5)',
  success: 'oklch(0.641 0.133 157.7)',
  successStrong: 'oklch(0.491 0.121 149.8)',
  successSubtle: 'oklch(0.956 0.021 156.8)',
  warning: 'oklch(0.784 0.159 73)',
  warningStrong: 'oklch(0.501 0.113 64.2)',
  warningSubtle: 'oklch(0.964 0.029 82.6)',
  danger: 'oklch(0.56 0.194 23.4)',
  dangerStrong: 'oklch(0.502 0.18 25.3)',
  dangerSubtle: 'oklch(0.957 0.018 17.5)',
  info: 'oklch(0.549 0.202 259.7)',
  infoSubtle: 'oklch(0.955 0.019 255.5)',
  chart1: 'oklch(0.55 0.202 259.7)',
  chart2: 'oklch(0.491 0.121 149.8)',
  chart3: 'oklch(0.501 0.113 64.2)',
  chart4: 'oklch(0.469 0.211 284.1)',
  chart5: 'oklch(0.506 0.186 357.2)',
  sidebar: 'oklch(0.991 0 0)',
  sidebarForeground: 'oklch(0.145 0 0)',
  sidebarBorder: 'oklch(0.922 0 0)',
  tones: {
    gray: { bg: 'oklch(0.958 0 0)', fg: 'oklch(0.439 0 0)' },
    blue: { bg: 'oklch(0.955 0.019 255.5)', fg: 'oklch(0.501 0.165 258.7)' },
    green: { bg: 'oklch(0.956 0.021 156.8)', fg: 'oklch(0.491 0.121 149.8)' },
    amber: { bg: 'oklch(0.964 0.029 82.6)', fg: 'oklch(0.501 0.113 64.2)' },
    pink: { bg: 'oklch(0.957 0.022 348.7)', fg: 'oklch(0.506 0.186 357.2)' },
    violet: { bg: 'oklch(0.948 0.024 296.1)', fg: 'oklch(0.469 0.211 284.1)' },
    red: { bg: 'oklch(0.957 0.018 17.5)', fg: 'oklch(0.502 0.18 25.3)' },
  },
};

/** Soft Neutral dark palette (OKLCH). */
export const darkTokens: SemanticColorTokens = {
  background: 'oklch(0.155 0 0)',
  foreground: 'oklch(0.946 0 0)',
  panel: 'oklch(0.183 0 0)',
  card: 'oklch(0.214 0 0)',
  sunken: 'oklch(0.24 0 0)',
  cardForeground: 'oklch(0.946 0 0)',
  popover: 'oklch(0.214 0 0)',
  popoverForeground: 'oklch(0.946 0 0)',
  primary: 'oklch(0.985 0 0)',
  primaryForeground: 'oklch(0.179 0 0)',
  primaryFrom: 'oklch(0.985 0 0)',
  primaryTo: 'oklch(0.902 0.005 286.3)',
  primaryRing: 'oklch(1 0 0)',
  secondary: 'oklch(0.24 0 0)',
  secondaryForeground: 'oklch(0.946 0 0)',
  muted: 'oklch(1 0 0 / 5%)',
  mutedForeground: 'oklch(0.686 0 0)',
  hover: 'oklch(1 0 0 / 8%)',
  accent: 'oklch(0.24 0 0)',
  accentForeground: 'oklch(0.946 0 0)',
  destructive: 'oklch(0.665 0.184 21.7)',
  destructiveForeground: 'oklch(0.145 0 0)',
  border: 'oklch(0.286 0.005 286.1)',
  input: 'oklch(0.286 0.005 286.1)',
  stroke: 'oklch(1 0 0 / 7%)',
  ring: 'oklch(0.529 0.008 286.1)',
  surface: 'oklch(0.214 0 0)',
  subtle: 'oklch(1 0 0 / 54%)',
  switchOff: 'oklch(0.303 0.007 286)',
  brand: 'oklch(0.695 0.161 258.6)',
  brandForeground: 'oklch(0.145 0 0)',
  brandStrong: 'oklch(0.811 0.095 258.8)',
  brandSubtle: 'oklch(0.501 0.165 258.7 / 15%)',
  success: 'oklch(0.641 0.133 157.7)',
  successStrong: 'oklch(0.822 0.115 154.2)',
  successSubtle: 'oklch(0.491 0.121 149.8 / 15%)',
  warning: 'oklch(0.784 0.159 73)',
  warningStrong: 'oklch(0.848 0.113 79.9)',
  warningSubtle: 'oklch(0.501 0.113 64.2 / 15%)',
  danger: 'oklch(0.665 0.184 21.7)',
  dangerStrong: 'oklch(0.792 0.12 20.1)',
  dangerSubtle: 'oklch(0.502 0.18 25.3 / 15%)',
  info: 'oklch(0.695 0.161 258.6)',
  infoSubtle: 'oklch(0.501 0.165 258.7 / 15%)',
  chart1: 'oklch(0.695 0.161 258.6)',
  chart2: 'oklch(0.822 0.115 154.2)',
  chart3: 'oklch(0.848 0.113 79.9)',
  chart4: 'oklch(0.799 0.111 293)',
  chart5: 'oklch(0.818 0.119 352.4)',
  sidebar: 'oklch(0.183 0 0)',
  sidebarForeground: 'oklch(0.946 0 0)',
  sidebarBorder: 'oklch(0.286 0.005 286.1)',
  tones: {
    gray: { bg: 'oklch(1 0 0 / 7%)', fg: 'oklch(0.82 0 0)' },
    blue: { bg: 'oklch(0.501 0.165 258.7 / 15%)', fg: 'oklch(0.811 0.095 258.8)' },
    green: { bg: 'oklch(0.491 0.121 149.8 / 15%)', fg: 'oklch(0.822 0.115 154.2)' },
    amber: { bg: 'oklch(0.501 0.113 64.2 / 15%)', fg: 'oklch(0.848 0.113 79.9)' },
    pink: { bg: 'oklch(0.506 0.186 357.2 / 15%)', fg: 'oklch(0.818 0.119 352.4)' },
    violet: { bg: 'oklch(0.469 0.211 284.1 / 15%)', fg: 'oklch(0.799 0.111 293)' },
    red: { bg: 'oklch(0.502 0.18 25.3 / 15%)', fg: 'oklch(0.792 0.12 20.1)' },
  },
};

export const radii = {
  sm: 4,
  md: 6,
  lg: 8,
  xl: 12,
  full: 9999,
} as const;

export const spacing = {
  xs: 4,
  sm: 8,
  md: 12,
  lg: 16,
  xl: 24,
  '2xl': 32,
} as const;

export const motion = {
  responseMs: 220,
  curve: 'cubic-bezier(0.22, 1, 0.36, 1)',
} as const;

export const typography = {
  fontSans:
    '"Inter Variable", Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Segoe UI", sans-serif',
  fontMono:
    "'SFMono-Regular', ui-monospace, Consolas, 'Liberation Mono', Menlo, monospace",
} as const;

export const designTokens = {
  colors: {
    light: lightTokens,
    dark: darkTokens,
  },
  radii,
  spacing,
  motion,
  typography,
} as const;

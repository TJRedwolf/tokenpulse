export interface TokenCategoryPalette {
  output: string;
  input: string;
  cacheWrite: string;
  cacheRead: string;
  costLine: string;
}

export const TOKEN_PALETTE_DARK: TokenCategoryPalette = {
  output: '#a78bfa',     // violet-400: highest per-token value, primary generation
  input: '#38bdf8',      // sky-400: fresh context input
  cacheWrite: '#fbbf24', // amber-400: cache creation / rebuild signal
  cacheRead: '#10b981',  // emerald-500: cache hit / savings signal
  costLine: '#fb7185',   // rose-400: high contrast overlay cost line
};

export const TOKEN_PALETTE_LIGHT: TokenCategoryPalette = {
  output: '#7c3aed',     // violet-600
  input: '#0284c7',      // sky-600
  cacheWrite: '#d97706', // amber-600
  cacheRead: '#059669',  // emerald-600
  costLine: '#e11d48',   // rose-600
};

export function getTokenPalette(isDark: boolean): TokenCategoryPalette {
  return isDark ? TOKEN_PALETTE_DARK : TOKEN_PALETTE_LIGHT;
}

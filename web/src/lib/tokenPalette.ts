export interface TokenCategoryPalette {
  output: string;
  input: string;
  cacheWrite: string;
  cacheRead: string;
  costLine: string;
}

export const TOKEN_PALETTE_DARK: TokenCategoryPalette = {
  output: '#a78bfa',     // violet-400: highest per-token value, primary generation
  input: '#22d3ee',      // cyan-400: fresh context input (brand secondary)
  cacheWrite: '#fbbf24', // amber-400: cache creation / rebuild signal
  cacheRead: '#10b981',  // emerald-500: cache hit / savings signal
  costLine: '#fb7185',   // rose-400: high contrast overlay cost line
};

export const TOKEN_PALETTE_LIGHT: TokenCategoryPalette = {
  output: '#7c3aed',     // violet-600
  input: '#0891b2',      // cyan-600 (brand secondary)
  cacheWrite: '#d97706', // amber-600
  cacheRead: '#059669',  // emerald-600
  costLine: '#e11d48',   // rose-600
};

export function getTokenPalette(isDark: boolean): TokenCategoryPalette {
  return isDark ? TOKEN_PALETTE_DARK : TOKEN_PALETTE_LIGHT;
}

export const TOOL_PALETTE_DARK = [
  '#60a5fa',
  '#a78bfa',
  '#f472b6',
  '#fbbf24',
  '#34d399',
  '#22d3ee',
  '#fb923c',
];

export const TOOL_PALETTE_LIGHT = [
  '#2563eb',
  '#7c3aed',
  '#db2777',
  '#d97706',
  '#059669',
  '#0891b2',
  '#ea580c',
];

export function getModelFamily(model: string, isDark: boolean): { family: string; color: string } {
  const lower = model.toLowerCase();
  if (lower.includes('claude')) {
    return { family: 'Claude', color: isDark ? '#f59e0b' : '#d97706' };
  }
  if (lower.includes('gemini')) {
    return { family: 'Gemini', color: isDark ? '#38bdf8' : '#0284c7' };
  }
  if (lower.includes('gpt') || lower.includes('openai') || /^o[134](-|$)/.test(lower)) {
    return { family: 'OpenAI', color: isDark ? '#10b981' : '#059669' };
  }
  if (lower.includes('deepseek')) {
    return { family: 'DeepSeek', color: isDark ? '#818cf8' : '#4f46e5' };
  }
  if (lower.includes('glm') || lower.includes('zhipu')) {
    return { family: 'GLM', color: isDark ? '#2dd4bf' : '#0d9488' };
  }
  if (lower.includes('qwen')) {
    return { family: 'Qwen', color: isDark ? '#a78bfa' : '#7c3aed' };
  }
  if (lower.includes('kimi') || lower.includes('moonshot')) {
    return { family: 'Kimi', color: isDark ? '#fb7185' : '#e11d48' };
  }
  if (lower.includes('minimax')) {
    return { family: 'MiniMax', color: isDark ? '#fb7185' : '#e11d48' };
  }
  return { family: 'Other', color: isDark ? '#71717a' : '#6b7280' };
}

export const MODEL_ICON_KEYS = [
  'claude',
  'openai',
  'gemini',
  'gemma',
  'deepseek',
  'qwen',
  'glm',
  'kimi',
  'minimax',
  'grok',
  'doubao',
  'mistral',
  'llama',
  'stepfun',
  'longcat',
  'cohere',
  'bedrock',
  'perplexity',
  'nvidia',
  'hunyuan',
  'wenxin',
  'spark',
  'yi',
  'baichuan',
  'internlm',
  'microsoft',
  'mimo',
  'kwaipilot',
  'ling',
  'inception',
  'ibm',
  'ai21',
  'v0',
  'nousresearch',
  'morph',
  'reka',
  'liquid',
  'google',
  'huggingface',
  'cognition',
  'reflection',
  'empiriolabs',
  'skywork',
  'jetbrains',
  'databricks',
  'deepinfra',
  'novita',
  'cloudflare',
  'baseten',
  'nebius',
  'fal',
  'replicate',
  'fireworks',
  'together',
  'snowflake',
  'ollama',
] as const;

export type ModelIconKey = (typeof MODEL_ICON_KEYS)[number];

export const TOOL_ICON_KEYS = [
  'claude-code',
  'codex',
  'gemini-cli',
  'opencode',
  'openclaw',
  'copilot',
  'kimi',
  'codebuddy',
  'workbuddy',
  'deepseek-harness',
  'codefuse',
  'qoder',
  'grok',
  'goose',
  'zcode',
  'pi',
  'omp',
  'craft',
  'droid',
  'devin',
  'minimax-code',
  'stepcode',
  'dim',
  'liveagent',
  'openmausbot',
  'hermes',
  'cursor',
  'cline',
  'roo-code',
  'kilocode',
  'zed',
  'kiro',
  'antigravity',
  'raft',
  'cindy',
  'alma',
  'catpaw',
  'otlp',
  'hook',
  'custom',
] as const;

export type ToolIconKey = (typeof TOOL_ICON_KEYS)[number];

export interface SvgIconDef {
  viewBox: string;
  fill?: string;
  fillRule?: 'evenodd';
  body: string;
}

const TOOL_ICON_SET = new Set<string>(TOOL_ICON_KEYS);

const TOOL_ALIASES: Record<string, ToolIconKey> = {
  claudecode: 'claude-code',
  'claude_code': 'claude-code',
  geminicli: 'gemini-cli',
  'gemini_cli': 'gemini-cli',
  'github-copilot': 'copilot',
  githubcopilot: 'copilot',
  'github_copilot': 'copilot',
  roocode: 'roo-code',
  'roo_code': 'roo-code',
  'kilo-code': 'kilocode',
  'kilo_code': 'kilocode',
  kilo: 'kilocode',
  'kiro-agent': 'kiro',
  'factory-droid': 'droid',
  factory: 'droid',
  dimcode: 'dim',
  'oh-my-pi': 'omp',
  'kimi-code': 'kimi',
  'grok-build': 'grok',
  slock: 'raft',
  'hermes-agent': 'hermes',
  hermesagent: 'hermes',
  'minimax_code': 'minimax-code',
  'deepseek_harness': 'deepseek-harness',
  opentelemetry: 'otlp',
  webhook: 'hook',
};

/**
 * Resolves a model ID or model family name to the most specific brand icon key.
 * Prefers model-specific marks (e.g. Claude, Gemini, Gemma, Qwen, GLM, Kimi, Grok, Doubao)
 * over generic parent-company marks, returning null for unknown/Other entries.
 */
export function resolveModelIconKey(modelOrFamily?: string | null): ModelIconKey | null {
  if (!modelOrFamily) return null;
  const lower = modelOrFamily.trim().toLowerCase();
  if (!lower || lower === 'other' || lower === '__other__' || lower === 'unknown') {
    return null;
  }

  // Model-specific marks first (before broader vendor/router prefixes like openrouter/, bedrock/, vertex/)
  if (
    lower.includes('claude') ||
    lower.includes('anthropic') ||
    /(^|[/:_.-])(sonnet|opus|haiku)($|[-_.:/0-9])/.test(lower)
  ) {
    return 'claude';
  }
  if (
    lower.includes('gpt') ||
    lower.includes('openai') ||
    lower.includes('chatgpt') ||
    lower.includes('codex') ||
    lower.includes('computer-use-preview') ||
    /(^|[/:_.-])(?:o[134]($|[-_.:/])|(?:babbage|davinci)-002)/.test(lower)
  ) {
    return 'openai';
  }
  if (lower.includes('gemma')) return 'gemma';
  if (lower.includes('gemini')) return 'gemini';
  if (lower.includes('deepseek')) return 'deepseek';
  if (
    lower.includes('qwen') ||
    lower.includes('qwq') ||
    lower.includes('tongyi') ||
    /(^|[/:_.-])qvq($|[-_.:/0-9])/.test(lower)
  ) {
    return 'qwen';
  }
  if (
    lower.includes('glm') ||
    lower.includes('zhipu') ||
    lower.includes('chatglm') ||
    lower.includes('codegeex') ||
    /(^|[/:_.-])z-?ai\//.test(lower)
  ) {
    return 'glm';
  }
  if (lower.includes('kimi') || lower.includes('moonshot')) return 'kimi';
  if (lower.includes('minimax') || lower.includes('abab')) return 'minimax';
  if (lower.includes('grok') || lower.includes('xai') || lower.includes('x-ai')) return 'grok';
  if (
    lower.includes('doubao') ||
    lower.includes('bytedance') ||
    lower.includes('skylark') ||
    lower.includes('volcengine') ||
    /(^|[/:_.-])seed[-_.:0-9]/.test(lower)
  ) {
    return 'doubao';
  }
  if (
    lower.includes('mistral') ||
    lower.includes('mixtral') ||
    lower.includes('codestral') ||
    lower.includes('pixtral') ||
    lower.includes('devstral') ||
    lower.includes('ministral') ||
    lower.includes('magistral')
  ) {
    return 'mistral';
  }

  // Specific long-tail models before generic llama/meta (e.g. nvidia/llama-3.1-nemotron)
  if (lower.includes('nemotron') || lower.includes('nvidia')) return 'nvidia';
  if (
    /(^|[^o])llama/.test(lower) ||
    lower === 'meta' ||
    lower.startsWith('meta/') ||
    lower.includes('/meta/') ||
    lower.includes('meta-models/') ||
    /(^|[/:_.-])muse[-_.:0-9]/.test(lower)
  ) {
    return 'llama';
  }
  if (lower.includes('stepfun') || lower.includes('stepaudio') || /(^|[/:_.-])step[-_.:0-9]/.test(lower)) {
    return 'stepfun';
  }
  if (lower.includes('longcat')) return 'longcat';
  if (
    lower.includes('cohere') ||
    /(^|[/:_.-])(?:c4ai[-_])?command[-_]/.test(lower) ||
    /(^|[/:_.-])aya[-_.:0-9]/.test(lower)
  ) {
    return 'cohere';
  }
  if (lower.includes('perplexity') || /(^|[/:_.-])sonar($|[-_.:/])/.test(lower)) return 'perplexity';
  if (
    lower.includes('hunyuan') ||
    lower.includes('tencent') ||
    /(^|[/:_.-])hy[-_.]?(?:[0-9]|t[0-9]|turbo|flash|lite|pro|vision)/.test(lower)
  ) {
    return 'hunyuan';
  }
  if (
    lower.includes('ernie') ||
    lower.includes('wenxin') ||
    lower.includes('qianfan') ||
    lower.includes('/baidu/') ||
    lower.includes('paddleocr')
  ) {
    return 'wenxin';
  }
  if (/(^|[/:_.-])spark($|[-_.:/0-9]|desk)/.test(lower) || lower.includes('xfyun')) return 'spark';
  if (/(^|[/:_.-])yi[-_.:0-9]/.test(lower) || lower === 'yi' || lower.includes('01-ai')) return 'yi';
  if (lower.includes('baichuan')) return 'baichuan';
  if (lower.includes('internlm') || lower.includes('internvl')) return 'internlm';
  if (
    /(^|[/:_.-])(?:phi[-_.:0-9]|mai[-_.:0-9]|raptor[-_.]mini)/.test(lower) ||
    lower.includes('microsoft') ||
    lower === 'azure/model-router' ||
    lower === 'azure_ai/model-router' ||
    lower === 'azure_ai/model_router' ||
    lower === 'azure/chat-latest'
  ) {
    return 'microsoft';
  }
  if (lower.includes('xiaomimimo') || /(^|[/:_.-])mimo($|[-_.:/0-9])/.test(lower)) return 'mimo';
  if (
    lower.includes('kwaipilot') ||
    lower.includes('kwaikat') ||
    /(^|[/:_.-])kat[-_.]coder/.test(lower)
  ) {
    return 'kwaipilot';
  }
  if (lower.includes('inclusionai') || /(^|[/:_.-])(?:ling|ring)[-_.:0-9]/.test(lower)) return 'ling';
  if (lower.includes('inception') || /(^|[/:_.-])mercury[-_.:0-9a-z]*/.test(lower)) return 'inception';
  if (
    /(^|[/:_.-])granite[-_.:0-9]/.test(lower) ||
    lower.includes('ibm-granite') ||
    /(^|[/:_.-])ibm[/:.-]/.test(lower) ||
    lower.startsWith('watsonx/')
  ) {
    return 'ibm';
  }
  if (lower.includes('ai21') || /(^|[/:_.-])(?:jamba|j2)[-_.:0-9]/.test(lower)) return 'ai21';
  if (/(^|[/:_.-])v0[-_.:0-9]/.test(lower) || lower.includes('vercel/v0')) return 'v0';
  if (
    lower.includes('nousresearch') ||
    /(^|[/:_.-])(?:nous[-_])?hermes[-_.:0-9]/.test(lower)
  ) {
    return 'nousresearch';
  }
  if (/(^|[/:_.-])morph[-_./]/.test(lower)) return 'morph';
  if (/(^|[/:_.-])reka[-_.:0-9a-z]/.test(lower)) return 'reka';
  if (/(^|[/:_.-])lfm[-_.:0-9]/.test(lower) || lower.includes('liquid/')) return 'liquid';
  if (lower.includes('starcoder') || lower.includes('huggingface')) return 'huggingface';
  if (lower.startsWith('cognition/') || lower.includes('/cognition/')) return 'cognition';
  if (lower.includes('/reflection/') || lower.startsWith('reflection/')) return 'reflection';
  if (lower.includes('/skywork/') || lower.startsWith('skywork/')) return 'skywork';
  if (lower.includes('/jetbrains/') || lower.includes('mellum')) return 'jetbrains';
  if (lower.startsWith('databricks/') || lower.includes('databricks-')) return 'databricks';
  if (
    lower.startsWith('google/') ||
    lower.includes('/google/') ||
    /(^|[/:_.-])(?:medlm|nano-banana|deep-research-p|text-unicorn)/.test(lower)
  ) {
    return 'google';
  }
  if (
    /(^|[/:_.-])(?:nova|titan)($|[-_.:/0-9])/.test(lower) ||
    lower.includes('bedrock') ||
    lower.startsWith('amazon.') ||
    lower.includes('.amazon.')
  ) {
    return 'bedrock';
  }
  // Generic platform/router pricing-tier fallbacks (after all specific model families)
  if (lower.startsWith('empiriolabs/')) return 'empiriolabs';
  if (lower.startsWith('deepinfra/')) return 'deepinfra';
  if (lower.startsWith('novita/')) return 'novita';
  if (lower.startsWith('cloudflare/')) return 'cloudflare';
  if (lower.startsWith('baseten/')) return 'baseten';
  if (lower.startsWith('nebius/')) return 'nebius';
  if (lower.startsWith('fal_ai/') || lower.startsWith('fal-ai/')) return 'fal';
  if (lower.startsWith('snowflake/') || lower.includes('/snowflake/') || lower.includes('snowflake-arctic')) {
    return 'snowflake';
  }
  if (lower.startsWith('replicate/')) return 'replicate';
  if (lower.startsWith('fireworks-ai-') || lower.startsWith('fireworks_ai/')) return 'fireworks';
  if (lower.startsWith('together-ai-') || lower.startsWith('together_ai/')) return 'together';
  if (lower.startsWith('azure_ai/') || lower.startsWith('azure/')) return 'microsoft';
  if (lower.startsWith('ollama') || lower.includes('/ollama')) return 'ollama';

  return null;
}

export function resolveToolIconKey(tool?: string | null): ToolIconKey | null {
  if (!tool) return null;
  const lower = tool.trim().toLowerCase();
  if (!lower || lower === '__other__' || lower === 'other' || lower === 'unknown') {
    return null;
  }
  if (TOOL_ICON_SET.has(lower)) {
    return lower as ToolIconKey;
  }
  return Object.prototype.hasOwnProperty.call(TOOL_ALIASES, lower)
    ? TOOL_ALIASES[lower]
    : null;
}

/**
 * Rewrites internal SVG id / url(#...) / href="#..." references with a unique per-instance
 * prefix so multiple inline SVGs on the same page never collide in the DOM.
 */
export function scopeSvgIds(body: string, scopeId: string): string {
  if (!body.includes('id="')) return body;
  const safeScope = scopeId.replace(/[^a-zA-Z0-9_-]/g, '');
  if (!safeScope) return body;

  const ids = new Set<string>();
  body.replace(/\bid="([^"]+)"/g, (_, id: string) => {
    ids.add(id);
    return '';
  });
  if (ids.size === 0) return body;

  let scoped = body;
  for (const id of ids) {
    const nextId = `${id}-${safeScope}`;
    scoped = scoped
      .split(`id="${id}"`)
      .join(`id="${nextId}"`)
      .split(`url(#${id})`)
      .join(`url(#${nextId})`)
      .split(`href="#${id}"`)
      .join(`href="#${nextId}"`);
  }
  return scoped;
}

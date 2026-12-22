package api

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	profileClaudeBareRe   = regexp.MustCompile(`(^|[/:_.-])(sonnet|opus|haiku)($|[-_.:/0-9])`)
	profileOpenAIOSeries  = regexp.MustCompile(`(^|[/:_.-])(o[134]($|[-_.:/])|(babbage|davinci)-002)`)
	profileQwenQvQRe      = regexp.MustCompile(`(^|[/:_.-])qvq($|[-_.:/0-9])`)
	profileZaiPrefixRe    = regexp.MustCompile(`(^|[/:_.-])z-?ai/`)
	profileSeedRe         = regexp.MustCompile(`(^|[/:_.-])seed[-_.:0-9]`)
	profileLlamaRe        = regexp.MustCompile(`(^|[^o])llama`)
	profileMuseRe         = regexp.MustCompile(`(^|[/:_.-])muse[-_.:0-9]`)
	profileStepRe         = regexp.MustCompile(`(^|[/:_.-])step[-_.:0-9]`)
	profileCommandRe      = regexp.MustCompile(`(^|[/:_.-])(c4ai[-_])?command[-_]`)
	profileAyaRe          = regexp.MustCompile(`(^|[/:_.-])aya[-_.:0-9]`)
	profileSonarRe        = regexp.MustCompile(`(^|[/:_.-])sonar($|[-_.:/])`)
	profileHunyuanShortRe = regexp.MustCompile(`(^|[/:_.-])hy[-_.]?([0-9]|t[0-9]|turbo|flash|lite|pro|vision)`)
	profileSparkRe        = regexp.MustCompile(`(^|[/:_.-])spark($|[-_.:/0-9]|desk)`)
	profileYiRe           = regexp.MustCompile(`(^|[/:_.-])yi[-_.:0-9]`)
	profileMicrosoftRe    = regexp.MustCompile(`(^|[/:_.-])(phi[-_.:0-9]|mai[-_.:0-9]|raptor[-_.]mini)`)
	profileMimoRe         = regexp.MustCompile(`(^|[/:_.-])mimo($|[-_.:/0-9])`)
	profileKatCoderRe     = regexp.MustCompile(`(^|[/:_.-])kat[-_.]coder`)
	profileLingRe         = regexp.MustCompile(`(^|[/:_.-])(ling|ring)[-_.:0-9]`)
	profileMercuryRe      = regexp.MustCompile(`(^|[/:_.-])mercury[-_.:0-9a-z]*`)
	profileGraniteRe      = regexp.MustCompile(`(^|[/:_.-])granite[-_.:0-9]`)
	profileIBMPrefixRe    = regexp.MustCompile(`(^|[/:_.-])ibm[/:.-]`)
	profileAI21Re         = regexp.MustCompile(`(^|[/:_.-])(jamba|j2)[-_.:0-9]`)
	profileV0Re           = regexp.MustCompile(`(^|[/:_.-])v0[-_.:0-9]`)
	profileHermesModelRe  = regexp.MustCompile(`(^|[/:_.-])(nous[-_])?hermes[-_.:0-9]`)
	profileMorphRe        = regexp.MustCompile(`(^|[/:_.-])morph[-_./]`)
	profileRekaRe         = regexp.MustCompile(`(^|[/:_.-])reka[-_.:0-9a-z]`)
	profileLiquidRe       = regexp.MustCompile(`(^|[/:_.-])lfm[-_.:0-9]`)
	profileGoogleNamedRe  = regexp.MustCompile(`(^|[/:_.-])(medlm|nano-banana|deep-research-p|text-unicorn)`)
	profileBedrockNamedRe = regexp.MustCompile(`(^|[/:_.-])(nova|titan)($|[-_.:/0-9])`)
	profileSVGIDAttrRe    = regexp.MustCompile(`\bid="([^"]+)"`)
)

var profileToolAliases = map[string]string{
	"claudecode":       "claude-code",
	"claude_code":      "claude-code",
	"geminicli":        "gemini-cli",
	"gemini_cli":       "gemini-cli",
	"github-copilot":   "copilot",
	"githubcopilot":    "copilot",
	"github_copilot":   "copilot",
	"roocode":          "roo-code",
	"roo_code":         "roo-code",
	"kilo-code":        "kilocode",
	"kilo_code":        "kilocode",
	"kilo":             "kilocode",
	"kiro-agent":       "kiro",
	"factory-droid":    "droid",
	"factory":          "droid",
	"dimcode":          "dim",
	"oh-my-pi":         "omp",
	"kimi-code":        "kimi",
	"grok-build":       "grok",
	"slock":            "raft",
	"hermes-agent":     "hermes",
	"hermesagent":      "hermes",
	"minimax_code":     "minimax-code",
	"deepseek_harness": "deepseek-harness",
	"opentelemetry":    "otlp",
	"webhook":          "hook",
}

var (
	profileFallbackModelIcon = profileBrandIconDef{
		viewBox: "0 0 24 24",
		body:    `<g fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M15 2v2M15 20v2M2 15h2M2 9h2M20 15h2M20 9h2M9 2v2M9 20v2"/></g>`,
	}
	profileFallbackToolIcon = profileBrandIconDef{
		viewBox: "0 0 24 24",
		body:    `<g fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/></g>`,
	}
)

// resolveProfileModelIconKey mirrors web/src/lib/brandIcons.ts resolveModelIconKey.
func resolveProfileModelIconKey(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" || lower == "other" || lower == "__other__" || lower == "unknown" {
		return ""
	}
	if strings.Contains(lower, "claude") || strings.Contains(lower, "anthropic") || profileClaudeBareRe.MatchString(lower) {
		return "claude"
	}
	if strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "openai") ||
		strings.Contains(lower, "chatgpt") ||
		strings.Contains(lower, "codex") ||
		strings.Contains(lower, "computer-use-preview") ||
		profileOpenAIOSeries.MatchString(lower) {
		return "openai"
	}
	if strings.Contains(lower, "gemma") {
		return "gemma"
	}
	if strings.Contains(lower, "gemini") {
		return "gemini"
	}
	if strings.Contains(lower, "deepseek") {
		return "deepseek"
	}
	if strings.Contains(lower, "qwen") || strings.Contains(lower, "qwq") || strings.Contains(lower, "tongyi") || profileQwenQvQRe.MatchString(lower) {
		return "qwen"
	}
	if strings.Contains(lower, "glm") ||
		strings.Contains(lower, "zhipu") ||
		strings.Contains(lower, "chatglm") ||
		strings.Contains(lower, "codegeex") ||
		profileZaiPrefixRe.MatchString(lower) {
		return "glm"
	}
	if strings.Contains(lower, "kimi") || strings.Contains(lower, "moonshot") {
		return "kimi"
	}
	if strings.Contains(lower, "minimax") || strings.Contains(lower, "abab") {
		return "minimax"
	}
	if strings.Contains(lower, "grok") || strings.Contains(lower, "xai") || strings.Contains(lower, "x-ai") {
		return "grok"
	}
	if strings.Contains(lower, "doubao") ||
		strings.Contains(lower, "bytedance") ||
		strings.Contains(lower, "skylark") ||
		strings.Contains(lower, "volcengine") ||
		profileSeedRe.MatchString(lower) {
		return "doubao"
	}
	if strings.Contains(lower, "mistral") ||
		strings.Contains(lower, "mixtral") ||
		strings.Contains(lower, "codestral") ||
		strings.Contains(lower, "pixtral") ||
		strings.Contains(lower, "devstral") ||
		strings.Contains(lower, "ministral") ||
		strings.Contains(lower, "magistral") {
		return "mistral"
	}

	if strings.Contains(lower, "nemotron") || strings.Contains(lower, "nvidia") {
		return "nvidia"
	}
	if profileLlamaRe.MatchString(lower) ||
		lower == "meta" ||
		strings.HasPrefix(lower, "meta/") ||
		strings.Contains(lower, "/meta/") ||
		strings.Contains(lower, "meta-models/") ||
		profileMuseRe.MatchString(lower) {
		return "llama"
	}
	if strings.Contains(lower, "stepfun") || strings.Contains(lower, "stepaudio") || profileStepRe.MatchString(lower) {
		return "stepfun"
	}
	if strings.Contains(lower, "longcat") {
		return "longcat"
	}
	if strings.Contains(lower, "cohere") || profileCommandRe.MatchString(lower) || profileAyaRe.MatchString(lower) {
		return "cohere"
	}
	if strings.Contains(lower, "perplexity") || profileSonarRe.MatchString(lower) {
		return "perplexity"
	}
	if strings.Contains(lower, "hunyuan") || strings.Contains(lower, "tencent") || profileHunyuanShortRe.MatchString(lower) {
		return "hunyuan"
	}
	if strings.Contains(lower, "ernie") ||
		strings.Contains(lower, "wenxin") ||
		strings.Contains(lower, "qianfan") ||
		strings.Contains(lower, "/baidu/") ||
		strings.Contains(lower, "paddleocr") {
		return "wenxin"
	}
	if profileSparkRe.MatchString(lower) || strings.Contains(lower, "xfyun") {
		return "spark"
	}
	if profileYiRe.MatchString(lower) || lower == "yi" || strings.Contains(lower, "01-ai") {
		return "yi"
	}
	if strings.Contains(lower, "baichuan") {
		return "baichuan"
	}
	if strings.Contains(lower, "internlm") || strings.Contains(lower, "internvl") {
		return "internlm"
	}
	if profileMicrosoftRe.MatchString(lower) ||
		strings.Contains(lower, "microsoft") ||
		lower == "azure/model-router" ||
		lower == "azure_ai/model-router" ||
		lower == "azure_ai/model_router" ||
		lower == "azure/chat-latest" {
		return "microsoft"
	}
	if strings.Contains(lower, "xiaomimimo") || profileMimoRe.MatchString(lower) {
		return "mimo"
	}
	if strings.Contains(lower, "kwaipilot") || strings.Contains(lower, "kwaikat") || profileKatCoderRe.MatchString(lower) {
		return "kwaipilot"
	}
	if strings.Contains(lower, "inclusionai") || profileLingRe.MatchString(lower) {
		return "ling"
	}
	if strings.Contains(lower, "inception") || profileMercuryRe.MatchString(lower) {
		return "inception"
	}
	if profileGraniteRe.MatchString(lower) ||
		strings.Contains(lower, "ibm-granite") ||
		profileIBMPrefixRe.MatchString(lower) ||
		strings.HasPrefix(lower, "watsonx/") {
		return "ibm"
	}
	if strings.Contains(lower, "ai21") || profileAI21Re.MatchString(lower) {
		return "ai21"
	}
	if profileV0Re.MatchString(lower) || strings.Contains(lower, "vercel/v0") {
		return "v0"
	}
	if strings.Contains(lower, "nousresearch") || profileHermesModelRe.MatchString(lower) {
		return "nousresearch"
	}
	if profileMorphRe.MatchString(lower) {
		return "morph"
	}
	if profileRekaRe.MatchString(lower) {
		return "reka"
	}
	if profileLiquidRe.MatchString(lower) || strings.Contains(lower, "liquid/") {
		return "liquid"
	}
	if strings.Contains(lower, "starcoder") || strings.Contains(lower, "huggingface") {
		return "huggingface"
	}
	if strings.HasPrefix(lower, "cognition/") || strings.Contains(lower, "/cognition/") {
		return "cognition"
	}
	if strings.Contains(lower, "/reflection/") || strings.HasPrefix(lower, "reflection/") {
		return "reflection"
	}
	if strings.Contains(lower, "/skywork/") || strings.HasPrefix(lower, "skywork/") {
		return "skywork"
	}
	if strings.Contains(lower, "/jetbrains/") || strings.Contains(lower, "mellum") {
		return "jetbrains"
	}
	if strings.HasPrefix(lower, "databricks/") || strings.Contains(lower, "databricks-") {
		return "databricks"
	}
	if strings.HasPrefix(lower, "google/") || strings.Contains(lower, "/google/") || profileGoogleNamedRe.MatchString(lower) {
		return "google"
	}
	if profileBedrockNamedRe.MatchString(lower) ||
		strings.Contains(lower, "bedrock") ||
		strings.HasPrefix(lower, "amazon.") ||
		strings.Contains(lower, ".amazon.") {
		return "bedrock"
	}
	if strings.HasPrefix(lower, "empiriolabs/") {
		return "empiriolabs"
	}
	if strings.HasPrefix(lower, "deepinfra/") {
		return "deepinfra"
	}
	if strings.HasPrefix(lower, "novita/") {
		return "novita"
	}
	if strings.HasPrefix(lower, "cloudflare/") {
		return "cloudflare"
	}
	if strings.HasPrefix(lower, "baseten/") {
		return "baseten"
	}
	if strings.HasPrefix(lower, "nebius/") {
		return "nebius"
	}
	if strings.HasPrefix(lower, "fal_ai/") || strings.HasPrefix(lower, "fal-ai/") {
		return "fal"
	}
	if strings.HasPrefix(lower, "snowflake/") || strings.Contains(lower, "/snowflake/") || strings.Contains(lower, "snowflake-arctic") {
		return "snowflake"
	}
	if strings.HasPrefix(lower, "replicate/") {
		return "replicate"
	}
	if strings.HasPrefix(lower, "fireworks-ai-") || strings.HasPrefix(lower, "fireworks_ai/") {
		return "fireworks"
	}
	if strings.HasPrefix(lower, "together-ai-") || strings.HasPrefix(lower, "together_ai/") {
		return "together"
	}
	if strings.HasPrefix(lower, "azure_ai/") || strings.HasPrefix(lower, "azure/") {
		return "microsoft"
	}
	if strings.HasPrefix(lower, "ollama") || strings.Contains(lower, "/ollama") {
		return "ollama"
	}
	return ""
}

// resolveProfileToolIconKey mirrors web/src/lib/brandIcons.ts resolveToolIconKey.
func resolveProfileToolIconKey(tool string) string {
	lower := strings.ToLower(strings.TrimSpace(tool))
	if lower == "" || lower == "__other__" || lower == "other" || lower == "unknown" {
		return ""
	}
	if _, ok := profileToolIcons[lower]; ok {
		return lower
	}
	return profileToolAliases[lower]
}

func scopeProfileSVGIconBody(body, scope string) string {
	if !strings.Contains(body, `id="`) || scope == "" {
		return body
	}
	matches := profileSVGIDAttrRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return body
	}
	seen := make(map[string]struct{}, len(matches))
	scoped := body
	for _, m := range matches {
		id := m[1]
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		nextID := id + "-" + scope
		scoped = strings.ReplaceAll(scoped, `id="`+id+`"`, `id="`+nextID+`"`)
		scoped = strings.ReplaceAll(scoped, `url(#`+id+`)`, `url(#`+nextID+`)`)
	}
	return scoped
}

func (card *profileSVG) renderBrandIcon(x, y, size int, def profileBrandIconDef, muted bool, scope string) {
	color := card.ink
	themeClass := "icon-ink"
	if muted {
		color = card.muted
		themeClass = "icon-muted"
	}
	fillAttr := ` fill="none"`
	if def.fill != "" {
		fillAttr = fmt.Sprintf(` fill="%s"`, def.fill)
	}
	ruleAttr := ""
	if def.fillRule != "" {
		ruleAttr = fmt.Sprintf(` fill-rule="%s"`, def.fillRule)
	}
	body := scopeProfileSVGIconBody(def.body, scope)
	fmt.Fprintf(card, `<svg x="%d" y="%d" width="%d" height="%d" viewBox="%s" color="%s"%s%s%s>%s</svg>`,
		x, y, size, size, def.viewBox, color, card.classAttr(themeClass, false), fillAttr, ruleAttr, body)
}

func (card *profileSVG) renderToolIcon(x, y, size int, tool, scope string) {
	if key := resolveProfileToolIconKey(tool); key != "" {
		if def, ok := profileToolIcons[key]; ok {
			card.renderBrandIcon(x, y, size, def, false, scope)
			return
		}
	}
	card.renderBrandIcon(x, y, size, profileFallbackToolIcon, true, scope)
}

func (card *profileSVG) renderModelIcon(x, y, size int, model, scope string) {
	if key := resolveProfileModelIconKey(model); key != "" {
		if def, ok := profileModelIcons[key]; ok {
			card.renderBrandIcon(x, y, size, def, false, scope)
			return
		}
	}
	card.renderBrandIcon(x, y, size, profileFallbackModelIcon, true, scope)
}

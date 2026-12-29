package api

import (
	"bytes"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

type profilePageCardView struct {
	Kind string
	Alt  string
}

type profilePageBadgeView struct {
	Metric string
	Alt    string
}

type profilePagePaletteCSS struct {
	BgL, TextL, MutedL, AccentL, BorderL, PillBgL template.CSS
	BgD, TextD, MutedD, AccentD, BorderD, PillBgD template.CSS
}

func formatWebsiteLabel(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	return parsed.Host + strings.TrimRight(parsed.EscapedPath(), "/")
}

func badgeMetricAlt(metric string, zh bool) string {
	switch metric {
	case "30d":
		if zh {
			return "近 30 天用量徽章"
		}
		return "30-day tokens badge"
	case "streak":
		if zh {
			return "连续活跃天数徽章"
		}
		return "Current streak badge"
	case "active":
		if zh {
			return "年度活跃天数徽章"
		}
		return "Active days badge"
	default:
		if zh {
			return "累计 Token 徽章"
		}
		return "All-time tokens badge"
	}
}

func serveProfilePage(event *core.RequestEvent, page protocol.ProfilePageSettings, options protocol.ProfileCardQuery) error {
	zh := options.Locale == "zh"
	label := func(zhText, enText string) string {
		if zh {
			return zhText
		}
		return enText
	}
	var cards []profilePageCardView
	if page.Overview {
		cards = append(cards, profilePageCardView{Kind: "overview", Alt: label("综合用量总览", "Usage overview")})
	}
	if page.Stats {
		cards = append(cards, profilePageCardView{Kind: "stats", Alt: label("个人用量统计", "Personal usage")})
	}
	if page.Heatmap {
		cards = append(cards, profilePageCardView{Kind: "heatmap", Alt: label("365 天活跃热力图", "365-day activity")})
	}
	if page.Trend {
		cards = append(cards, profilePageCardView{Kind: "trend", Alt: label("近 30 天用量趋势", "30-day usage trend")})
	}
	if page.Tools {
		cards = append(cards, profilePageCardView{Kind: "tools", Alt: label("常用 AI 工具分布", "Top AI tools")})
	}
	if page.Models {
		cards = append(cards, profilePageCardView{Kind: "models", Alt: label("常用模型分布", "Top AI models")})
	}

	var badges []profilePageBadgeView
	if page.Badge {
		metrics := page.BadgeMetrics
		if len(metrics) == 0 {
			metrics = defaultBadgeMetrics
		}
		for _, m := range metrics {
			badges = append(badges, profilePageBadgeView{
				Metric: m,
				Alt:    badgeMetricAlt(m, zh),
			})
		}
	}

	skinName := options.Skin
	if skinName == "default" {
		skinName = ""
	}
	skin := resolveProfileSkin(skinName)
	accentL := skin.light.accent
	accentD := skin.dark.accent
	if options.Accent != "" {
		accentL = "#" + options.Accent
		accentD = "#" + options.Accent
	}
	paletteCSS := profilePagePaletteCSS{
		BgL:     template.CSS(skin.pageBgL),
		TextL:   template.CSS(skin.light.ink),
		MutedL:  template.CSS(skin.light.muted),
		AccentL: template.CSS(accentL),
		BorderL: template.CSS(skin.light.border),
		PillBgL: template.CSS(skin.light.surface),
		BgD:     template.CSS(skin.pageBgD),
		TextD:   template.CSS(skin.dark.ink),
		MutedD:  template.CSS(skin.dark.muted),
		AccentD: template.CSS(accentD),
		BorderD: template.CSS(skin.dark.border),
		PillBgD: template.CSS(skin.dark.surface),
	}

	badgeHeight := profileBadgeHeight
	if options.Compact {
		badgeHeight = profileBadgeCompactHeight
	}

	view := struct {
		Username, Nickname, Bio     string
		Website, WebsiteLabel       string
		Cards                       []profilePageCardView
		Badges                      []profilePageBadgeView
		BadgeHeight                 int
		Locale, Theme, Skin, Accent string
		Palette                     profilePagePaletteCSS
	}{
		Username:     page.Username,
		Nickname:     page.Nickname,
		Bio:          page.Bio,
		Website:      page.Website,
		WebsiteLabel: formatWebsiteLabel(page.Website),
		Cards:        cards,
		Badges:       badges,
		BadgeHeight:  badgeHeight,
		Locale:       options.Locale,
		Theme:        options.Theme,
		Skin:         skinName,
		Accent:       options.Accent,
		Palette:      paletteCSS,
	}
	var body bytes.Buffer
	if err := publicProfileHTML.Execute(&body, view); err != nil {
		return event.InternalServerError("Failed to render profile.", err)
	}
	event.Response.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	return event.Blob(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

var publicProfileHTML = template.Must(template.New("profile").Parse(`<!doctype html>
<html lang="{{.Locale}}" class="{{.Theme}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="icon" href="/favicon.ico?v=2" sizes="48x48">
<link rel="icon" type="image/svg+xml" href="/favicon.svg?v=2">
<link rel="icon" type="image/png" sizes="192x192" href="/icon-192.png?v=2">
<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png?v=2">
<title>{{if .Nickname}}{{.Nickname}}{{else}}@{{.Username}}{{end}} · TokenPulse</title>
<style>
:root{color-scheme:light;--bg:{{.Palette.BgL}};--text:{{.Palette.TextL}};--muted:{{.Palette.MutedL}};--accent:{{.Palette.AccentL}};--border:{{.Palette.BorderL}};--pill:{{.Palette.PillBgL}}}
.auto{color-scheme:light dark}
.dark{color-scheme:dark;--bg:{{.Palette.BgD}};--text:{{.Palette.TextD}};--muted:{{.Palette.MutedD}};--accent:{{.Palette.AccentD}};--border:{{.Palette.BorderD}};--pill:{{.Palette.PillBgD}}}
@media (prefers-color-scheme:dark){.auto{--bg:{{.Palette.BgD}};--text:{{.Palette.TextD}};--muted:{{.Palette.MutedD}};--accent:{{.Palette.AccentD}};--border:{{.Palette.BorderD}};--pill:{{.Palette.PillBgD}}}}
body{margin:0;color:var(--text);background:var(--bg);font:16px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif}
main{max-width:760px;margin:auto;padding:24px clamp(16px,5vw,36px) 52px}
nav,header,footer{display:flex;align-items:center;gap:14px;flex-wrap:wrap}
nav{gap:8px 10px}
nav,footer{font-size:14px;color:var(--muted)}
nav strong{margin-right:auto;color:var(--text);font-size:17px;display:flex;align-items:center;gap:8px}
.nav-controls{display:inline-flex;align-items:center;gap:10px;margin-left:auto}
.themes{display:inline-flex;align-items:center;gap:2px;padding:2px 4px;border-radius:999px;border:1px solid var(--border);background:var(--pill)}
.themes a,.themes span{padding:2px 6px;border-radius:999px;font-size:12px;text-decoration:none;white-space:nowrap}
.themes .active{color:var(--text);font-weight:600}
svg{color:var(--accent)}
a{color:inherit;text-underline-offset:4px;padding:6px 0}
a:hover{color:var(--accent)}
header{margin:clamp(28px,5vw,48px) 0 22px;gap:8px 12px;overflow-wrap:anywhere}
h1{margin:0;font-size:clamp(26px,5.5vw,38px);letter-spacing:-.035em;line-height:1.2}
.handle{display:inline-flex;align-items:center;padding:2px 10px;border-radius:999px;border:1px solid var(--border);background:var(--pill);font-size:13px;font-weight:500;color:var(--accent)}
p{width:100%;margin:0;white-space:pre-wrap;color:var(--muted)}
.website{width:100%;font-size:14px;color:var(--muted);padding:0;display:inline-flex;align-items:center;gap:6px}
.badges{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin:0 0 20px}
.badges picture,.badges img{display:block;width:auto;height:{{.BadgeHeight}}px;margin:0}
section{margin:16px 0;border-radius:16px;overflow:hidden}
section picture,section img{display:block;width:100%;height:auto;margin:auto}
footer{margin-top:32px;padding-top:16px;border-top:1px solid var(--border);font-size:13px;justify-content:space-between;gap:8px 16px}
</style>
</head>
<body>
{{$zh := eq .Locale "zh"}}{{$auto := eq .Theme "auto"}}{{$light := eq .Theme "light"}}{{$dark := eq .Theme "dark"}}{{$user := .Username}}{{$locale := .Locale}}{{$theme := .Theme}}{{$skin := .Skin}}{{$accent := .Accent}}{{$badgeH := .BadgeHeight}}
<main>
<nav>
<strong><svg width="24" height="24" viewBox="0 0 64 64" fill="none" aria-hidden="true"><defs><radialGradient id="tp-nav-bg" cx="34%" cy="26%" r="74%"><stop offset="0%" stop-color="#11272b"/><stop offset="58%" stop-color="#091216"/><stop offset="100%" stop-color="#05090c"/></radialGradient><linearGradient id="tp-nav-rim" x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="50%" stop-color="#10b981"/><stop offset="100%" stop-color="#22d3ee"/></linearGradient><radialGradient id="tp-nav-glow" cx="50%" cy="50%" r="50%"><stop offset="0%" stop-color="#14b8a6" stop-opacity="0.34"/><stop offset="100%" stop-color="#091216" stop-opacity="0"/></radialGradient><linearGradient id="tp-nav-top" x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="52%" stop-color="#10b981"/><stop offset="100%" stop-color="#059669"/></linearGradient><linearGradient id="tp-nav-bot" x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#67e8f9"/><stop offset="55%" stop-color="#06b6d4"/><stop offset="100%" stop-color="#0284c7"/></linearGradient><clipPath id="tp-nav-shape"><path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z"/></clipPath><mask id="tp-nav-cut" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64"><rect x="0" y="0" width="64" height="64" fill="#ffffff"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56" stroke="#000000" stroke-width="5.0" stroke-linecap="round" stroke-linejoin="round"/></mask></defs><circle cx="32" cy="32" r="29.5" fill="url(#tp-nav-bg)"/><circle cx="32" cy="32" r="28.6" stroke="url(#tp-nav-rim)" stroke-width="1.8"/><circle cx="32" cy="32" r="22" fill="url(#tp-nav-glow)"/><g mask="url(#tp-nav-cut)"><g clip-path="url(#tp-nav-shape)"><path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill="url(#tp-nav-top)"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill="url(#tp-nav-bot)"/></g></g></svg>TokenPulse</strong>
<span class="nav-controls"><a href="?locale={{if $zh}}en{{else}}zh{{end}}&amp;theme={{.Theme}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{if $zh}}English{{else}}中文{{end}}</a>
<span class="themes">{{if $auto}}<span class="active" aria-current="true">{{if $zh}}自动{{else}}Auto{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=auto{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{if $zh}}自动{{else}}Auto{{end}}</a>{{end}}{{if $light}}<span class="active" aria-current="true">{{if $zh}}浅色{{else}}Light{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=light{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{if $zh}}浅色{{else}}Light{{end}}</a>{{end}}{{if $dark}}<span class="active" aria-current="true">{{if $zh}}深色{{else}}Dark{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=dark{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{if $zh}}深色{{else}}Dark{{end}}</a>{{end}}</span></span>
</nav>
<header>
{{if .Nickname}}<h1 dir="auto">{{.Nickname}}</h1><span class="handle">@{{.Username}}</span>{{else}}<h1>@{{.Username}}</h1>{{end}}
{{if .Bio}}<p dir="auto">{{.Bio}}</p>{{end}}
{{if .Website}}<a class="website" href="{{.Website}}" target="_blank" rel="noopener noreferrer">{{.WebsiteLabel}}</a>{{end}}
</header>
{{if .Badges}}<div class="badges">{{range .Badges}}{{if $auto}}<picture><source media="(prefers-color-scheme: dark)" srcset="/u/{{$user}}/badge.svg?locale={{$locale}}&amp;theme=dark&amp;metric={{.Metric}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"><source media="(prefers-color-scheme: light)" srcset="/u/{{$user}}/badge.svg?locale={{$locale}}&amp;theme=light&amp;metric={{.Metric}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"><img height="{{$badgeH}}" alt="{{.Alt}}" src="/u/{{$user}}/badge.svg?locale={{$locale}}&amp;theme=auto&amp;metric={{.Metric}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"></picture>{{else}}<img height="{{$badgeH}}" alt="{{.Alt}}" src="/u/{{$user}}/badge.svg?locale={{$locale}}&amp;theme={{$theme}}&amp;metric={{.Metric}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{end}}{{end}}</div>{{end}}
{{range .Cards}}<section>{{if $auto}}<picture><source media="(prefers-color-scheme: dark)" srcset="/u/{{$user}}/{{.Kind}}.svg?locale={{$locale}}&amp;theme=dark{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"><source media="(prefers-color-scheme: light)" srcset="/u/{{$user}}/{{.Kind}}.svg?locale={{$locale}}&amp;theme=light{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"><img width="760" alt="{{.Alt}}" src="/u/{{$user}}/{{.Kind}}.svg?locale={{$locale}}&amp;theme=auto{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}"></picture>{{else}}<img width="760" alt="{{.Alt}}" src="/u/{{$user}}/{{.Kind}}.svg?locale={{$locale}}&amp;theme={{$theme}}{{if $skin}}&amp;skin={{$skin}}{{end}}{{if $accent}}&amp;accent={{$accent}}{{end}}">{{end}}</section>{{end}}
<footer><span>{{if $zh}}数据来自作者的个人用量记录，按作者设置的时区统计。{{else}}Based on the author's personal usage in their chosen time zone.{{end}}</span><a href="https://github.com/TJRedwolf/tokenpulse" target="_blank" rel="noopener noreferrer">{{if $zh}}由 TokenPulse 驱动{{else}}Powered by TokenPulse{{end}}</a></footer>
</main>
</body>
</html>`))

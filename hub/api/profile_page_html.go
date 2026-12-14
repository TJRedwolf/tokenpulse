package api

import (
	"bytes"
	"html/template"
	"net/http"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

func serveProfilePage(event *core.RequestEvent, page protocol.ProfilePageSettings, options protocol.ProfileCardQuery) error {
	view := struct {
		Username, Nickname, Bio string
		Stats, Heatmap          bool
		Locale, Theme           string
	}{page.Username, page.Nickname, page.Bio, page.Stats, page.Heatmap, options.Locale, options.Theme}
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
<title>{{if .Nickname}}{{.Nickname}}{{else}}@{{.Username}}{{end}} · TokenPulse</title>
<style>
:root{color-scheme:light;--bg:#f6f8f8;--text:#18181b;--muted:#596473;--accent:#047857;--border:#dfe3e8}
.auto{color-scheme:light dark}
.dark{color-scheme:dark;--bg:#0b0c0e;--text:#fafafa;--muted:#a1a1aa;--accent:#34d399;--border:#303037}
@media (prefers-color-scheme:dark){.auto{--bg:#0b0c0e;--text:#fafafa;--muted:#a1a1aa;--accent:#34d399;--border:#303037}}
body{margin:0;color:var(--text);background:var(--bg);font:16px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif}
main{max-width:760px;margin:auto;padding:24px clamp(16px,5vw,36px) 48px}
nav,header,footer{display:flex;align-items:center;gap:16px;flex-wrap:wrap}
nav,footer{font-size:14px;color:var(--muted)}
nav strong{margin-right:auto;color:var(--text);font-size:17px;display:flex;align-items:center;gap:8px}
.themes{display:inline-flex;align-items:center;gap:8px}
.themes .active{color:var(--text);font-weight:600}
svg,header span{color:var(--accent)}
a{color:inherit;text-underline-offset:4px;padding:6px 0}
a:hover{color:var(--accent)}
header{margin:clamp(30px,6vw,58px) 0 24px;gap:8px 14px;overflow-wrap:anywhere}
h1{margin:0;font-size:clamp(28px,6vw,40px);letter-spacing:-.035em;line-height:1.2}
p{width:100%;margin:0;white-space:pre-wrap;color:var(--muted)}
picture,img{display:block;width:100%;height:auto;margin:auto}
section{margin:18px 0;border-radius:16px;overflow:hidden}
footer{margin-top:30px;padding-top:16px;border-top:1px solid var(--border);font-size:13px;justify-content:space-between;gap:8px 16px}
</style>
</head>
<body>
{{$zh := eq .Locale "zh"}}{{$auto := eq .Theme "auto"}}{{$light := eq .Theme "light"}}{{$dark := eq .Theme "dark"}}
<main>
<nav>
<strong><svg width="28" height="24" viewBox="0 0 28 24" aria-hidden="true"><path d="M1 12h6l4-10 6 20 4-10h6" stroke="currentColor" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round" fill="none"/></svg>TokenPulse</strong>
<a href="?locale={{if $zh}}en{{else}}zh{{end}}&amp;theme={{.Theme}}">{{if $zh}}English{{else}}中文{{end}}</a>
<span class="themes">{{if $auto}}<span class="active" aria-current="true">{{if $zh}}自动{{else}}Auto{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=auto">{{if $zh}}自动{{else}}Auto{{end}}</a>{{end}}{{if $light}}<span class="active" aria-current="true">{{if $zh}}浅色{{else}}Light{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=light">{{if $zh}}浅色{{else}}Light{{end}}</a>{{end}}{{if $dark}}<span class="active" aria-current="true">{{if $zh}}深色{{else}}Dark{{end}}</span>{{else}}<a href="?locale={{.Locale}}&amp;theme=dark">{{if $zh}}深色{{else}}Dark{{end}}</a>{{end}}</span>
</nav>
<header>
{{if .Nickname}}<h1 dir="auto">{{.Nickname}}</h1><span>@{{.Username}}</span>{{else}}<h1>@{{.Username}}</h1>{{end}}
{{if .Bio}}<p dir="auto">{{.Bio}}</p>{{end}}
</header>
{{if .Stats}}<section>{{if $auto}}<picture><source media="(prefers-color-scheme: dark)" srcset="/u/{{.Username}}/stats.svg?locale={{.Locale}}&amp;theme=dark"><source media="(prefers-color-scheme: light)" srcset="/u/{{.Username}}/stats.svg?locale={{.Locale}}&amp;theme=light"><img width="760" height="240" alt="{{if $zh}}个人用量统计{{else}}Personal usage{{end}}" src="/u/{{.Username}}/stats.svg?locale={{.Locale}}&amp;theme=auto"></picture>{{else}}<img width="760" height="240" alt="{{if $zh}}个人用量统计{{else}}Personal usage{{end}}" src="/u/{{.Username}}/stats.svg?locale={{.Locale}}&amp;theme={{.Theme}}">{{end}}</section>{{end}}
{{if .Heatmap}}<section>{{if $auto}}<picture><source media="(prefers-color-scheme: dark)" srcset="/u/{{.Username}}/heatmap.svg?locale={{.Locale}}&amp;theme=dark"><source media="(prefers-color-scheme: light)" srcset="/u/{{.Username}}/heatmap.svg?locale={{.Locale}}&amp;theme=light"><img width="760" height="218" alt="{{if $zh}}365 天活跃热力图{{else}}365-day activity{{end}}" src="/u/{{.Username}}/heatmap.svg?locale={{.Locale}}&amp;theme=auto"></picture>{{else}}<img width="760" height="218" alt="{{if $zh}}365 天活跃热力图{{else}}365-day activity{{end}}" src="/u/{{.Username}}/heatmap.svg?locale={{.Locale}}&amp;theme={{.Theme}}">{{end}}</section>{{end}}
<footer><span>{{if $zh}}数据来自作者的个人用量记录，按作者设置的时区统计。{{else}}Based on the author's personal usage in their chosen time zone.{{end}}</span><a href="https://github.com/TJRedwolf/tokenpulse" target="_blank" rel="noopener noreferrer">{{if $zh}}由 TokenPulse 驱动{{else}}Powered by TokenPulse{{end}}</a></footer>
</main>
</body>
</html>`))

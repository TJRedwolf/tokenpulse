package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

var profileUsername = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)
var errProfileNameTaken = errors.New("public profile address is already in use")

func profilePageHasCards(page protocol.ProfilePageSettings) bool {
	return page.Stats || page.Heatmap || page.Tools || page.Models || page.Trend
}

func validateProfileWebsite(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	if len(trimmed) > 200 || strings.ContainsAny(trimmed, " \t\r\n\x00\\") {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	host := parsed.Hostname()
	if host == "" || !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return "", false
	}
	return parsed.String(), true
}

func profilePageSettings(record *core.Record) protocol.ProfilePageSettings {
	if record == nil {
		return protocol.ProfilePageSettings{}
	}
	period := record.GetString("breakdown_range")
	if !isValidProfileRange(period) {
		period = "all"
	}
	return protocol.ProfilePageSettings{
		Enabled:        record.GetBool("enabled"),
		Username:       record.GetString("username"),
		Nickname:       record.GetString("nickname"),
		Bio:            record.GetString("bio"),
		Website:        record.GetString("website"),
		TimeZone:       record.GetString("tz"),
		Stats:          record.GetBool("stats"),
		Heatmap:        record.GetBool("heatmap"),
		Tools:          record.GetBool("tools"),
		Models:         record.GetBool("models"),
		Trend:          record.GetBool("trend"),
		BreakdownRange: period,
		ShowCost:       record.GetBool("show_cost"),
	}
}

func parseProfilePage(body io.Reader) (protocol.ProfilePageSettings, error) {
	var page protocol.ProfilePageSettings
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&page); err != nil {
		return page, err
	}
	page.Nickname = strings.TrimSpace(page.Nickname)
	page.Bio = strings.TrimSpace(page.Bio)
	website, validWebsite := validateProfileWebsite(page.Website)
	page.Website = website
	if page.BreakdownRange == "" {
		page.BreakdownRange = "all"
	}
	if decoder.Decode(new(any)) != io.EOF || !page.Enabled || !profilePageHasCards(page) ||
		!profileUsername.MatchString(page.Username) || !validWebsite || !isValidProfileRange(page.BreakdownRange) ||
		strings.ContainsAny(page.Nickname, "\r\n\x00") ||
		utf8.RuneCountInString(page.Nickname) > 40 || utf8.RuneCountInString(page.Bio) > 160 || strings.ContainsRune(page.Bio, 0) ||
		page.TimeZone == "" || page.TimeZone == "Local" || len(page.TimeZone) > 64 {
		return page, errors.New("invalid public profile settings")
	}
	_, err := time.LoadLocation(page.TimeZone)
	return page, err
}

func handleProfilePageSettings(event *core.RequestEvent) error {
	event.Response.Header().Set("Cache-Control", "private, no-store")
	owner := event.Auth.Id
	if event.Request.Method == http.MethodGet {
		record, err := event.App.FindFirstRecordByData("profile_pages", "owner", owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return event.InternalServerError("Failed to read profile settings.", err)
		}
		return event.JSON(http.StatusOK, profilePageSettings(record))
	}
	var page protocol.ProfilePageSettings
	if event.Request.Method == http.MethodPut {
		var err error
		page, err = parseProfilePage(event.Request.Body)
		if err != nil {
			return event.BadRequestError("Invalid public profile settings.", err)
		}
	}
	err := event.App.RunInTransaction(func(app core.App) error {
		record, err := app.FindFirstRecordByData("profile_pages", "owner", owner)
		if errors.Is(err, sql.ErrNoRows) {
			if !page.Enabled {
				return nil
			}
			collection, err := app.FindCollectionByNameOrId("profile_pages")
			if err != nil {
				return err
			}
			record = core.NewRecord(collection)
			record.Set("owner", owner)
		} else if err != nil {
			return err
		}
		if page.Enabled {
			if page.Username != record.GetString("username") {
				_, err := app.FindFirstRecordByData("profile_pages", "username", page.Username)
				if err == nil {
					return errProfileNameTaken
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			record.Set("username", page.Username)
			record.Set("nickname", page.Nickname)
			record.Set("bio", page.Bio)
			record.Set("website", page.Website)
			record.Set("tz", page.TimeZone)
			record.Set("stats", page.Stats)
			record.Set("heatmap", page.Heatmap)
			record.Set("tools", page.Tools)
			record.Set("models", page.Models)
			record.Set("trend", page.Trend)
			record.Set("breakdown_range", page.BreakdownRange)
			record.Set("show_cost", page.ShowCost)
		}
		record.Set("enabled", page.Enabled)
		if err := app.Save(record); err != nil {
			return err
		}
		page = profilePageSettings(record)
		return nil
	})
	if errors.Is(err, errProfileNameTaken) {
		return event.Error(http.StatusConflict, "Public profile address is taken.", nil)
	}
	if err != nil {
		return event.InternalServerError("Failed to save profile settings.", err)
	}
	if !page.Enabled {
		invalidateProfileCachesOwner(event.App, owner)
	}
	return event.JSON(http.StatusOK, page)
}

func profileCardEnabled(page protocol.ProfilePageSettings, card string) bool {
	switch card {
	case "stats.svg":
		return page.Stats
	case "heatmap.svg":
		return page.Heatmap
	case "tools.svg":
		return page.Tools
	case "models.svg":
		return page.Models
	case "trend.svg":
		return page.Trend
	default:
		return false
	}
}

func handlePublicProfile(event *core.RequestEvent) error {
	headers := event.Response.Header()
	headers.Set("Cache-Control", "no-store")
	headers.Set("CDN-Cache-Control", "no-store")
	headers.Set("Cloudflare-CDN-Cache-Control", "no-store")
	headers.Set("Pragma", "no-cache")
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("X-Robots-Tag", "noindex, nofollow")
	headers.Set("Referrer-Policy", "no-referrer")
	username := event.Request.PathValue("username")
	card := event.Request.PathValue("card")
	cardKind := strings.TrimSuffix(card, ".svg")
	if strings.HasSuffix(event.Request.URL.Path, "/") ||
		!profileUsername.MatchString(username) ||
		(card != "" && (!strings.HasSuffix(card, ".svg") || !isValidProfileCardKind(cardKind))) {
		return event.NotFoundError("Not found.", nil)
	}
	record, err := event.App.FindFirstRecordByData("profile_pages", "username", username)
	if errors.Is(err, sql.ErrNoRows) {
		return event.NotFoundError("Not found.", nil)
	}
	if err != nil {
		return event.InternalServerError("Failed to load public profile.", err)
	}
	page := profilePageSettings(record)
	if !page.Enabled || !profilePageHasCards(page) || (card != "" && !profileCardEnabled(page, card)) {
		return event.NotFoundError("Not found.", nil)
	}
	options := protocol.ProfileCardQuery{
		Kind:     cardKind,
		TimeZone: page.TimeZone,
		Locale:   "zh",
		Theme:    "auto",
		Range:    page.BreakdownRange,
		ShowCost: page.ShowCost && cardKind == "stats",
	}
	params, err := url.ParseQuery(event.Request.URL.RawQuery)
	if err != nil {
		return event.BadRequestError("Invalid profile options.", nil)
	}
	for key, values := range params {
		if len(values) != 1 {
			return event.BadRequestError("Invalid profile options.", nil)
		}
		val := values[0]
		switch {
		case key == "locale" && (val == "zh" || val == "en"):
			options.Locale = val
		case key == "theme" && isValidProfileTheme(val):
			options.Theme = val
		case card != "" && key == "hide_border":
			parsed, ok := parseProfileBoolParam(val)
			if !ok {
				return event.BadRequestError("Invalid profile options.", nil)
			}
			options.HideBorder = parsed
		case card != "" && key == "bg" && val == "transparent":
			options.TransparentBg = true
		default:
			return event.BadRequestError("Invalid profile options.", nil)
		}
	}
	if card != "" {
		return serveProfileCard(event, record.GetString("owner"), options, true)
	}
	return serveProfilePage(event, page, options)
}

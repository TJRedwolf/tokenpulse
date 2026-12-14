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

func profilePageSettings(record *core.Record) protocol.ProfilePageSettings {
	if record == nil {
		return protocol.ProfilePageSettings{}
	}
	return protocol.ProfilePageSettings{
		Enabled: record.GetBool("enabled"), Username: record.GetString("username"),
		Nickname: record.GetString("nickname"), Bio: record.GetString("bio"),
		TimeZone: record.GetString("tz"), Stats: record.GetBool("stats"), Heatmap: record.GetBool("heatmap"),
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
	if decoder.Decode(new(any)) != io.EOF || !page.Enabled || (!page.Stats && !page.Heatmap) ||
		!profileUsername.MatchString(page.Username) || strings.ContainsAny(page.Nickname, "\r\n\x00") ||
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
			record.Set("tz", page.TimeZone)
			record.Set("stats", page.Stats)
			record.Set("heatmap", page.Heatmap)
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
		defaultProfileActivityCache.invalidateOwner(event.App, owner)
	}
	return event.JSON(http.StatusOK, page)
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
	if strings.HasSuffix(event.Request.URL.Path, "/") ||
		!profileUsername.MatchString(username) ||
		(card != "" && card != "stats.svg" && card != "heatmap.svg") {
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
	if !page.Enabled || (!page.Stats && !page.Heatmap) || (card == "stats.svg" && !page.Stats) || (card == "heatmap.svg" && !page.Heatmap) {
		return event.NotFoundError("Not found.", nil)
	}
	options := protocol.ProfileCardQuery{Kind: strings.TrimSuffix(card, ".svg"), TimeZone: page.TimeZone, Locale: "zh", Theme: "auto"}
	params, err := url.ParseQuery(event.Request.URL.RawQuery)
	if err != nil {
		return event.BadRequestError("Invalid profile options.", nil)
	}
	for key, values := range params {
		switch {
		case key == "locale" && len(values) == 1 && (values[0] == "zh" || values[0] == "en"):
			options.Locale = values[0]
		case key == "theme" && len(values) == 1 && (values[0] == "light" || values[0] == "dark" || values[0] == "auto"):
			options.Theme = values[0]
		default:
			return event.BadRequestError("Invalid profile options.", nil)
		}
	}
	if card != "" {
		return serveProfileCard(event, record.GetString("owner"), options, true)
	}
	return serveProfilePage(event, page, options)
}

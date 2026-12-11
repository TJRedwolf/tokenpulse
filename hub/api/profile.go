package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const maxProfileNameLen = 128

func handleGetProfile(e *core.RequestEvent) error {
	if e.Auth == nil {
		return e.UnauthorizedError("Authentication required.", nil)
	}
	return e.JSON(http.StatusOK, userRecordToProfileDTO(e.Auth))
}

func handleUpdateProfile(e *core.RequestEvent) error {
	if e.Auth == nil {
		return e.UnauthorizedError("Authentication required.", nil)
	}
	if e.Auth.Collection() == nil || e.Auth.Collection().Name != "users" {
		return e.BadRequestError("Only user accounts can update profile settings.", nil)
	}

	var req protocol.UpdateProfileRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid profile update payload.", err)
	}

	setClauses := make([]string, 0, 2)
	params := dbx.Params{"id": e.Auth.Id}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if len(name) > maxProfileNameLen {
			return e.BadRequestError(fmt.Sprintf("Name exceeds max length %d.", maxProfileNameLen), nil)
		}
		setClauses = append(setClauses, "name = {:name}")
		params["name"] = name
	}
	if req.ShareTeamView != nil {
		setClauses = append(setClauses, "share_team_view = {:share_team_view}")
		params["share_team_view"] = *req.ShareTeamView
	}

	user := e.Auth
	if len(setClauses) > 0 {
		query := "UPDATE users SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
		if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			return e.InternalServerError("Failed to update profile.", err)
		}
		if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
			user = refreshed
		}
	}

	return e.JSON(http.StatusOK, userRecordToProfileDTO(user))
}

func userRecordToProfileDTO(u *core.Record) protocol.UserProfileDTO {
	role := u.GetString("role")
	if role == "" {
		role = "member"
	}
	return protocol.UserProfileDTO{
		ID:            u.Id,
		Email:         u.GetString("email"),
		Name:          u.GetString("name"),
		Role:          role,
		TeamGroup:     u.GetString("team_group"),
		ShareTeamView: u.GetBool("share_team_view"),
	}
}

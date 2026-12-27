package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const maxProfileNameLen = 128

type profilePatch protocol.UpdateProfileRequest

func (p *profilePatch) UnmarshalJSON(data []byte) error {
	// encoding/json would silently replace invalid UTF-8 with U+FFFD.
	if !utf8.Valid(data) {
		return errors.New("profile update must be valid UTF-8")
	}
	return json.Unmarshal(data, (*protocol.UpdateProfileRequest)(p))
}

type profileValidationError struct {
	err error
}

func (e *profileValidationError) Error() string {
	return e.err.Error()
}

func handleGetProfile(e *core.RequestEvent) error {
	if e.Auth == nil {
		return e.UnauthorizedError("Authentication required.", nil)
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	user := e.Auth
	if e.Auth.Collection() != nil && e.Auth.Collection().Name == "users" {
		if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
			user = refreshed
		}
	}
	return e.JSON(http.StatusOK, userRecordToProfileDTO(user))
}

func validProfileText(raw string) bool {
	return utf8.ValidString(raw) && strings.IndexFunc(raw, unicode.IsControl) < 0
}

func normalizeProfileName(raw string) (string, error) {
	if !validProfileText(raw) {
		return "", errors.New("Name must be valid UTF-8 without control characters.")
	}
	name := strings.TrimSpace(raw)
	if len(name) > maxProfileNameLen {
		return "", fmt.Errorf("Name exceeds max length %d.", maxProfileNameLen)
	}
	return name, nil
}

func validateProjectAliasPatch(patch map[string]string) error {
	if len(patch) > protocol.MaxProjectAliases*2 {
		return fmt.Errorf("too many project alias updates in a single request (max %d)", protocol.MaxProjectAliases*2)
	}
	for hash, raw := range patch {
		if !protocol.IsValidProjectHash(hash) {
			return fmt.Errorf("invalid project hash %q", hash)
		}
		// Check before trimming so a control-only value cannot delete an alias.
		if !validProfileText(raw) {
			return fmt.Errorf("project alias for %q must be valid UTF-8 without control characters", hash)
		}
		trimmed := strings.TrimSpace(raw)
		if utf8.RuneCountInString(trimmed) > protocol.MaxProjectAliasLen {
			return fmt.Errorf("project alias for %q exceeds max length %d", hash, protocol.MaxProjectAliasLen)
		}
	}
	return nil
}

func handleUpdateProfile(e *core.RequestEvent) error {
	if e.Auth == nil {
		return e.UnauthorizedError("Authentication required.", nil)
	}
	if e.Auth.Collection() == nil || e.Auth.Collection().Name != "users" {
		return e.BadRequestError("Only user accounts can update profile settings.", nil)
	}
	e.Response.Header().Set("Cache-Control", "no-store")

	var req profilePatch
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid profile update payload.", err)
	}

	setClauses := make([]string, 0, 3)
	params := dbx.Params{"id": e.Auth.Id}

	if req.Name != nil {
		name, err := normalizeProfileName(*req.Name)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		setClauses = append(setClauses, "name = {:name}")
		params["name"] = name
	}
	if req.ShareTeamView != nil {
		setClauses = append(setClauses, "share_team_view = {:share_team_view}")
		params["share_team_view"] = *req.ShareTeamView
	}
	if req.ProjectAliases != nil {
		if err := validateProjectAliasPatch(req.ProjectAliases); err != nil {
			return e.BadRequestError(err.Error(), err)
		}
	}

	user := e.Auth
	if req.ProjectAliases != nil {
		err := e.App.RunInTransaction(func(txApp core.App) error {
			latest, err := txApp.FindRecordById("users", e.Auth.Id)
			if err != nil {
				return err
			}
			merged := readUserProjectAliases(latest)
			if merged == nil {
				merged = make(map[string]string, len(req.ProjectAliases))
			}
			for hash, raw := range req.ProjectAliases {
				trimmed := strings.TrimSpace(raw)
				if trimmed == "" {
					delete(merged, hash)
				} else {
					merged[hash] = trimmed
				}
			}
			validated, err := protocol.ValidateProjectAliases(merged)
			if err != nil {
				return &profileValidationError{err: err}
			}
			encoded, err := json.Marshal(validated)
			if err != nil {
				return err
			}
			txClauses := append(append([]string(nil), setClauses...), "project_aliases = {:project_aliases}")
			txParams := cloneParams(params)
			txParams["project_aliases"] = string(encoded)
			query := "UPDATE users SET " + strings.Join(txClauses, ", ") + " WHERE id = {:id}"
			_, err = txApp.DB().NewQuery(query).Bind(txParams).Execute()
			return err
		})
		if err != nil {
			var verr *profileValidationError
			if errors.As(err, &verr) {
				return e.BadRequestError(verr.Error(), verr.err)
			}
			return e.InternalServerError("Failed to update profile.", err)
		}
		if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
			user = refreshed
		}
	} else if len(setClauses) > 0 {
		query := "UPDATE users SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
		if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			return e.InternalServerError("Failed to update profile.", err)
		}
		if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
			user = refreshed
		}
	} else if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
		user = refreshed
	}

	return e.JSON(http.StatusOK, userRecordToProfileDTO(user))
}

func readUserProjectAliases(u *core.Record) map[string]string {
	if u == nil {
		return nil
	}
	var raw map[string]string
	if err := u.UnmarshalJSONField("project_aliases", &raw); err != nil || len(raw) == 0 {
		return nil
	}
	cleaned, err := protocol.ValidateProjectAliases(raw)
	if err != nil || len(cleaned) == 0 {
		return nil
	}
	return cleaned
}

func userRecordToProfileDTO(u *core.Record) protocol.UserProfileDTO {
	role := u.GetString("role")
	if role == "" {
		role = "member"
	}
	return protocol.UserProfileDTO{
		ID:             u.Id,
		Email:          u.GetString("email"),
		Name:           u.GetString("name"),
		Role:           role,
		TeamGroup:      u.GetString("team_group"),
		ShareTeamView:  u.GetBool("share_team_view"),
		ProjectAliases: readUserProjectAliases(u),
	}
}

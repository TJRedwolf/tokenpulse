package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
)

const deviceContextKey = "tokenpulse_device"

// GenerateDeviceToken creates a cryptographically random Bearer token and its SHA-256 hex hash.
func GenerateDeviceToken() (plaintext string, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate random token: %w", err)
	}
	plaintext = "tp_dev_" + hex.EncodeToString(buf)
	return plaintext, HashToken(plaintext), nil
}

// HashToken returns the lowercase SHA-256 hex digest of a plaintext device token.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// RequireDeviceToken validates the Authorization: Bearer <token> header against devices.token_hash.
func RequireDeviceToken() *hook.Handler[*core.RequestEvent] {
	return &hook.Handler[*core.RequestEvent]{
		Id: "tokenpulse_require_device_token",
		Func: func(e *core.RequestEvent) error {
			authHeader := strings.TrimSpace(e.Request.Header.Get("Authorization"))
			if authHeader == "" {
				return e.UnauthorizedError("Missing Authorization header.", nil)
			}

			token, ok := parseBearerToken(authHeader)
			if !ok {
				return e.UnauthorizedError("Authorization header must use Bearer scheme.", nil)
			}

			if token == "" {
				return e.UnauthorizedError("Empty Bearer token.", nil)
			}

			hash := HashToken(token)
			device := &core.Record{}
			err := e.App.RecordQuery("devices").
				AndWhere(dbx.NewExp("token_hash != ''")).
				AndWhere(dbx.HashExp{"token_hash": hash}).
				Limit(1).
				One(device)
			if err != nil {
				return e.UnauthorizedError("Invalid device token.", nil)
			}
			if device.GetBool("disabled") {
				return e.ForbiddenError("Device is disabled.", nil)
			}

			e.Set(deviceContextKey, device)
			return e.Next()
		},
	}
}

// DeviceFromEvent retrieves the authenticated device record attached by RequireDeviceToken.
func parseBearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.Contains(parts[1], ",") {
		return "", false
	}
	return parts[1], true
}

func DeviceFromEvent(e *core.RequestEvent) *core.Record {
	v := e.Get(deviceContextKey)
	if v == nil {
		return nil
	}
	rec, _ := v.(*core.Record)
	return rec
}

// IsPublicReadOnly returns true when TOKENPULSE_PUBLIC_READONLY is enabled ("true", "1", or "yes").
func IsPublicReadOnly() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_PUBLIC_READONLY")))
	return v == "true" || v == "1" || v == "yes"
}

// IsGuest returns true when the request is unauthenticated (no user record or superuser auth).
func IsGuest(e *core.RequestEvent) bool {
	return e.Auth == nil && !e.HasSuperuserAuth()
}

// RequireAuthOrPublicReadOnly allows authenticated requests, or unauthenticated requests when
// TOKENPULSE_PUBLIC_READONLY is enabled. Otherwise it responds with 401 Unauthorized.
func RequireAuthOrPublicReadOnly() *hook.Handler[*core.RequestEvent] {
	return &hook.Handler[*core.RequestEvent]{
		Id: "tokenpulse_require_auth_or_public_readonly",
		Func: func(e *core.RequestEvent) error {
			if e.Auth != nil || e.HasSuperuserAuth() || IsPublicReadOnly() {
				return e.Next()
			}
			return e.UnauthorizedError("The request requires valid record authorization token.", nil)
		},
	}
}

// IsAdmin returns true when the request is authenticated as a PocketBase superuser or a user with role == "admin".
func IsAdmin(e *core.RequestEvent) bool {
	if e.HasSuperuserAuth() {
		return true
	}
	if e.Auth == nil {
		return false
	}
	return strings.EqualFold(e.Auth.GetString("role"), "admin")
}

// VisibleOwnerIDs returns the set of user IDs whose devices and usage records the caller may view.
// If isAll is true, the caller is an admin (or a read-only guest when public read-only is enabled)
// and no owner restriction applies.
func VisibleOwnerIDs(app core.App, e *core.RequestEvent) (ownerIDs []string, isAll bool, err error) {
	if IsAdmin(e) {
		return nil, true, nil
	}
	if e.Auth == nil {
		if IsPublicReadOnly() {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("unauthenticated request")
	}

	seen := map[string]struct{}{e.Auth.Id: {}}
	ownerIDs = []string{e.Auth.Id}

	teamGroup := strings.TrimSpace(e.Auth.GetString("team_group"))
	if e.Auth.GetBool("share_team_view") && teamGroup != "" {
		// Bind the literal group directly so filter-language escaping cannot
		// change Unicode group names such as those containing a BOM.
		peers, err := app.FindAllRecords(
			"users",
			dbx.HashExp{"team_group": teamGroup, "share_team_view": true},
		)
		if err != nil {
			return nil, false, fmt.Errorf("find team_group peers: %w", err)
		}
		for _, peer := range peers {
			if _, ok := seen[peer.Id]; !ok {
				seen[peer.Id] = struct{}{}
				ownerIDs = append(ownerIDs, peer.Id)
			}
		}
	}

	return ownerIDs, false, nil
}

// CanViewOwner reports whether the authenticated user may view resources owned by ownerID.
func CanViewOwner(app core.App, e *core.RequestEvent, ownerID string) (bool, error) {
	ids, isAll, err := VisibleOwnerIDs(app, e)
	if err != nil {
		return false, err
	}
	if isAll {
		return true, nil
	}
	for _, id := range ids {
		if id == ownerID {
			return true, nil
		}
	}
	return false, nil
}

// CanModifyDevice reports whether the authenticated user may edit or delete the given device.
func CanModifyDevice(e *core.RequestEvent, device *core.Record) bool {
	if IsAdmin(e) {
		return true
	}
	if e.Auth == nil || device == nil {
		return false
	}
	return device.GetString("owner") == e.Auth.Id
}

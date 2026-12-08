package updater

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// DetectDeployMode determines whether the agent is running inside a container ("docker")
// or as a standalone host binary ("binary").
func DetectDeployMode() string {
	return detectDeployModeWith(os.Getenv, os.Stat, os.ReadFile)
}

func detectDeployModeWith(
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
	readFile func(string) ([]byte, error),
) string {
	if mode := strings.ToLower(strings.TrimSpace(getenv("TOKENPULSE_DEPLOY_MODE"))); mode == protocol.DeployModeDocker || mode == protocol.DeployModeBinary {
		return mode
	}

	if _, err := stat("/.dockerenv"); err == nil {
		return protocol.DeployModeDocker
	}
	if _, err := stat("/run/.containerenv"); err == nil {
		return protocol.DeployModeDocker
	}

	if data, err := readFile("/proc/1/cgroup"); err == nil {
		lower := strings.ToLower(string(data))
		for _, marker := range []string{"docker", "containerd", "kubepods", "podman"} {
			if strings.Contains(lower, marker) {
				return protocol.DeployModeDocker
			}
		}
	}

	return protocol.DeployModeBinary
}

// ResolvedExecutable returns the current executable path with symlinks resolved.
func ResolvedExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// UpdaterWebhookConfig returns the configured updater webhook URL and optional bearer token
// from TOKENPULSE_UPDATER_WEBHOOK_URL and TOKENPULSE_UPDATER_WEBHOOK_TOKEN.
func UpdaterWebhookConfig() (webhookURL, token string) {
	rawURL := strings.TrimSpace(os.Getenv("TOKENPULSE_UPDATER_WEBHOOK_URL"))
	if !isHTTPURL(rawURL) {
		return "", ""
	}
	return rawURL, strings.TrimSpace(os.Getenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN"))
}

func isHTTPURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

// CanSelfUpdate reports whether the agent can update itself via in-place binary replacement
// or a configured Docker updater webhook.
func CanSelfUpdate(deployMode string) bool {
	switch deployMode {
	case protocol.DeployModeBinary:
		exe, err := ResolvedExecutable()
		if err != nil {
			return false
		}
		return isDirWritable(filepath.Dir(exe))
	case protocol.DeployModeDocker:
		webhookURL, _ := UpdaterWebhookConfig()
		return webhookURL != ""
	default:
		return false
	}
}

func canSelfUpdateForPath(deployMode, exePath string) bool {
	if deployMode != protocol.DeployModeBinary || exePath == "" {
		return false
	}
	return isDirWritable(filepath.Dir(exePath))
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".tokenpulse-update-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// CleanupOldBinary removes any leftover <exe>.old file from a previous self-update.
func CleanupOldBinary() {
	exe, err := ResolvedExecutable()
	if err != nil {
		var exeErr error
		exe, exeErr = os.Executable()
		if exeErr != nil {
			return
		}
	}
	_ = os.Remove(exe + ".old")
}

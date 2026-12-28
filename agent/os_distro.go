package main

import (
	"bufio"
	"bytes"
	"os"
	"runtime"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// detectOSDistro reads Linux /etc/os-release (or /usr/lib/os-release) in pure read-only mode
// when running natively on Linux. Containerized agents return "" because container /etc/os-release
// reflects the container base image (e.g. Alpine) rather than the host OS.
func detectOSDistro(deployMode string) string {
	return detectOSDistroWith(runtime.GOOS, deployMode, os.ReadFile)
}

func detectOSDistroWith(goos, deployMode string, readFile func(string) ([]byte, error)) string {
	if goos != "linux" || deployMode == protocol.DeployModeDocker {
		return ""
	}
	for _, candidate := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		data, err := readFile(candidate)
		if err != nil || len(data) == 0 {
			continue
		}
		if id := parseOSReleaseID(data); id != "" {
			return id
		}
	}
	return ""
}

func parseOSReleaseID(data []byte) string {
	var idVal, idLikeVal string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "ID":
			idVal = protocol.SanitizeOSDistro(v)
		case "ID_LIKE":
			if idLikeVal == "" {
				for _, part := range strings.Fields(v) {
					if clean := protocol.SanitizeOSDistro(part); clean != "" {
						idLikeVal = clean
						break
					}
				}
			}
		}
	}
	if idVal != "" {
		return idVal
	}
	return idLikeVal
}

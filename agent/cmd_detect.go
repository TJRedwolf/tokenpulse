package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/agent/updater"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func detectCmd(args []string) error {
	fs := flag.NewFlagSet("detect", flag.ContinueOnError)
	var opts config.LoadOptions
	var asJSON bool
	var verbose bool
	var toolFilter string
	fs.StringVar(&opts.ConfigPath, "config", "", "path to YAML config")
	fs.StringVar(&opts.Name, "name", "", "device name")
	fs.StringVar(&opts.URL, "url", "", "hub URL")
	fs.StringVar(&opts.Token, "token", "", "device token")
	fs.StringVar(&opts.TokenFile, "token-file", "", "path to file containing device token")
	fs.DurationVar(&opts.Interval, "interval", 0, "scan/heartbeat interval")
	fs.StringVar(&opts.Listen, "listen", "", "optional passive HTTP receiver listen address")
	fs.BoolVar(&asJSON, "json", false, "output detection results as JSON")
	fs.BoolVar(&verbose, "verbose", false, "show configured scan roots and disabled tools")
	fs.StringVar(&toolFilter, "tool", "", "filter output to a single tool name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	warnCLIToken(opts.Token)
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}

	adapterList := buildAdapters(cfg)
	if tf := strings.ToLower(strings.TrimSpace(toolFilter)); tf != "" {
		var filtered []adapters.AgentAdapter
		for _, a := range adapterList {
			if strings.EqualFold(a.Name(), tf) {
				filtered = append(filtered, a)
			}
		}
		adapterList = filtered
	}

	results, _ := detectActiveTools(cfg, adapterList)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if verbose {
		if len(cfg.DisabledTools) > 0 {
			fmt.Printf("Disabled tools: %s\n", strings.Join(cfg.DisabledTools, ", "))
		}
		if len(cfg.ScanRoots.Global) > 0 {
			fmt.Printf("Global scan roots: %s\n", strings.Join(cfg.ScanRoots.Global, ", "))
		}
	}
	fmt.Printf("%-14s %-10s %-10s %-10s %-40s %s\n", "TOOL", "DETECTED", "READABLE", "FILES", "PATHS", "ERROR")
	for _, r := range results {
		paths := "-"
		if len(r.Paths) > 0 {
			paths = strings.Join(r.Paths, ", ")
		}
		errMsg := "-"
		if strings.TrimSpace(r.Error) != "" {
			errMsg = strings.TrimSpace(r.Error)
		}
		fmt.Printf("%-14s %-10v %-10v %-10d %-40s %s\n", r.Tool, r.Detected, r.Readable, r.FileCount, paths, errMsg)
	}
	return nil
}

func detectStatusHeartbeat(cfg *config.Config, list []adapters.AgentAdapter, deviceID string) protocol.HeartbeatRequest {
	_, activeTools := detectActiveTools(cfg, list)
	return protocol.HeartbeatRequest{
		DeviceID:     deviceID,
		DeviceName:   cfg.DeviceName,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		AgentVersion: version,
		ActiveTools:  activeTools,
	}
}

func statusCmd(args []string) error {
	opts, err := parseCommonFlags("status", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	if cfg.DeviceID != "" {
		st.SetDeviceID(cfg.DeviceID)
	}
	if st.Dirty() {
		_ = st.Save()
	}

	req := detectStatusHeartbeat(cfg, buildAdapters(cfg), st.DeviceID())

	hubStatus := "unconfigured"
	if cfg.HubURL != "" {
		cli, cliErr := newHubClient(cfg)
		if cliErr != nil {
			hubStatus = fmt.Sprintf("invalid client config (%v)", cliErr)
		} else {
			deployMode := updater.DetectDeployMode()
			canSelfUpdate := updater.TrustedUpdateHub(cfg.HubURL) && updater.CanSelfUpdate(deployMode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req.OSDistro = detectOSDistro(deployMode)
			req.Timestamp = time.Now().UTC()
			req.DeployMode = deployMode
			req.CanSelfUpdate = &canSelfUpdate
			_, err := cli.Heartbeat(ctx, req)
			if err != nil {
				hubStatus = fmt.Sprintf("unreachable (%v)", err)
			} else {
				hubStatus = "connected"
			}
		}
	}

	fmt.Printf("Device ID:      %s\n", st.DeviceID())
	fmt.Printf("Device Name:    %s\n", cfg.DeviceName)
	fmt.Printf("Hub URL:        %s\n", redactURL(cfg.HubURL))
	fmt.Printf("Hub Status:     %s\n", hubStatus)
	fmt.Printf("Today Sent:     %d\n", st.TodaySent())
	fmt.Printf("Offline Queue:  %d\n", st.QueueLen())
	fmt.Printf("Active Tools:   %s\n", strings.Join(req.ActiveTools, ", "))
	return nil
}

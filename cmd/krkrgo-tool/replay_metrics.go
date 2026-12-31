package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/eslzzyl/krkrgo/internal/host"
)

type replayMetricsReport struct {
	Project       string             `json:"project"`
	GOOS          string             `json:"goos"`
	GOARCH        string             `json:"goarch"`
	GoVersion     string             `json:"go_version"`
	GOMAXPROCS    int                `json:"gomaxprocs"`
	Revision      string             `json:"revision,omitempty"`
	Modified      bool               `json:"modified"`
	StepMS        uint64             `json:"step_ms"`
	AdvanceMS     uint64             `json:"advance_ms,omitempty"`
	Budget        uint64             `json:"budget"`
	OpenProjectNS time.Duration      `json:"open_project_ns"`
	StartupNS     time.Duration      `json:"startup_ns"`
	AdvanceTickNS time.Duration      `json:"advance_tick_ns,omitempty"`
	Replay        host.ReplayMetrics `json:"replay"`
}

func newReplayMetricsReport(project string, stepMS, advanceMS, budget uint64) replayMetricsReport {
	report := replayMetricsReport{
		Project:    project,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		GoVersion:  runtime.Version(),
		GOMAXPROCS: runtime.GOMAXPROCS(0),
		StepMS:     stepMS,
		AdvanceMS:  advanceMS,
		Budget:     budget,
	}
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range build.Settings {
			switch setting.Key {
			case "vcs.revision":
				report.Revision = setting.Value
			case "vcs.modified":
				report.Modified = setting.Value == "true"
			}
		}
	}
	return report
}

func validateReplayMetricsPath(path string, otherPaths ...string) error {
	if path == "-" {
		return errors.New("--metrics requires a file path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("metrics path: %w", err)
	}
	file, _ := os.Stat(abs)
	for _, other := range otherPaths {
		if other == "" || other == "-" {
			continue
		}
		otherAbs, err := filepath.Abs(other)
		if err != nil {
			return fmt.Errorf("replay path: %w", err)
		}
		same := abs == otherAbs || (runtime.GOOS == "windows" && strings.EqualFold(abs, otherAbs))
		if !same && file != nil {
			otherFile, err := os.Stat(otherAbs)
			same = err == nil && os.SameFile(file, otherFile)
		}
		if same {
			return fmt.Errorf("--metrics must use a separate file from %q", other)
		}
	}
	return nil
}

func (report replayMetricsReport) write(path string) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create replay metrics: %w", err)
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(report), file.Close()); err != nil {
		return fmt.Errorf("write replay metrics: %w", err)
	}
	return nil
}

package cmd

import (
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	telemetryLogFileEnv    = "LUCY_TELEMETRY_LOG_FILE"
	telemetryUploadTimeout = 30 * time.Second
)

// spawnTelemetryUpload starts a detached copy of this binary to drain the
// outbox. The parent neither waits for it nor reports its failure.
func (r *Runner) spawnTelemetryUpload() {
	executable, err := os.Executable()
	if err != nil {
		r.invocation.Logger.Debug("telemetry upload not detached", "error", err)
		return
	}
	child := exec.Command(executable, "telemetry", "upload")
	child.Env = telemetryUploadEnvironment(r.logPath)
	child.Stdin = nil
	child.Stdout = nil
	child.Stderr = nil
	detachProcess(child)
	if err := child.Start(); err != nil {
		r.invocation.Logger.Debug("telemetry upload not detached", "error", err)
		return
	}
	pid := child.Process.Pid
	if err := child.Process.Release(); err != nil {
		r.invocation.Logger.Debug("telemetry upload release failed", "error", err)
		return
	}
	r.invocation.Logger.Debug("telemetry upload detached", "pid", pid)
}

func telemetryUploadEnvironment(logPath string) []string {
	if logPath == "" {
		return os.Environ()
	}
	prefix := telemetryLogFileEnv + "="
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		env = append(env, entry)
	}
	return append(env, prefix+logPath)
}

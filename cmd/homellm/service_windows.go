package main

import (
	"fmt"
	"os/exec"
	"strings"
)

// taskService is a scheduled task that starts at boot, whether or not anyone is logged in
// (S4U: no stored password), as the installing user, and is restarted if it exits - the setup
// deploy/install-windows.ps1 used to write by hand. Not a Windows service: that would run as
// LocalSystem, away from the user's Ollama models and ComfyUI.
type taskService struct{}

func newService() service { return taskService{} }

const taskName = "HomeLLM"

func ps(script string) (string, error) {
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// psQuote quotes a value for a single-quoted PowerShell string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// winArg quotes one command-line argument the way Windows programs parse them.
func winArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func (taskService) install(exe string, args []string, logPath string) error {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = winArg(a)
	}
	script := `
$ErrorActionPreference = 'Stop'
if (Get-ScheduledTask -TaskName ` + psQuote(taskName) + ` -ErrorAction SilentlyContinue) {
  Stop-ScheduledTask -TaskName ` + psQuote(taskName) + `
  Unregister-ScheduledTask -TaskName ` + psQuote(taskName) + ` -Confirm:$false
}
$action = New-ScheduledTaskAction -Execute ` + psQuote(exe) + ` -Argument ` + psQuote(strings.Join(quoted, " ")) + `
$user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType S4U -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask -TaskName ` + psQuote(taskName) + ` -Action $action -Trigger (New-ScheduledTaskTrigger -AtStartup) -Principal $principal -Settings $settings | Out-Null
Start-ScheduledTask -TaskName ` + psQuote(taskName)
	_, err := ps(script)
	return err
}

func (taskService) uninstall() error {
	_, err := ps(`if (Get-ScheduledTask -TaskName ` + psQuote(taskName) + ` -ErrorAction SilentlyContinue) {
  Stop-ScheduledTask -TaskName ` + psQuote(taskName) + `
  Unregister-ScheduledTask -TaskName ` + psQuote(taskName) + ` -Confirm:$false }`)
	return err
}

func (taskService) start() error {
	_, err := ps(`Start-ScheduledTask -TaskName ` + psQuote(taskName))
	return err
}

func (taskService) stop() error {
	_, err := ps(`Stop-ScheduledTask -TaskName ` + psQuote(taskName) + `; Get-Process homellm -ErrorAction SilentlyContinue | Stop-Process -Force`)
	return err
}

func (taskService) status() (string, error) {
	out, err := ps(`$t = Get-ScheduledTask -TaskName ` + psQuote(taskName) + ` -ErrorAction SilentlyContinue; if ($t) { $t.State.ToString() } else { 'not installed' }`)
	return strings.ToLower(out), err
}

package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

// `homellm service install|uninstall|start|stop|restart|status`: run HomeLLM in the background,
// started at boot (or login) and restarted if it exits, using each OS's own service manager:
// a launchd agent on macOS, a systemd user unit on Linux and a boot-time scheduled task on
// Windows (service_<os>.go). It runs this same binary with -config, so all settings come from
// the config file (`homellm init` writes one).

// service is the per-OS service manager.
type service interface {
	install(exe string, args []string, logPath string) error
	uninstall() error
	start() error
	stop() error
	status() (string, error)
}

const serviceName = "homellm"

func runService(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: homellm service install [-config file] | uninstall | start | stop | restart | status")
		os.Exit(2)
	}
	fset := flag.NewFlagSet("service "+args[0], flag.ExitOnError)
	cfg := fset.String("config", defaultConfigPath(), "settings file the service runs with")
	fset.Parse(args[1:])
	svc := newService()

	switch args[0] {
	case "install":
		cfgPath, _ := filepath.Abs(*cfg)
		if _, err := os.Stat(cfgPath); err != nil {
			fatal("no settings file at "+cfgPath+" (run `homellm init` first)", err)
		}
		exe, err := os.Executable()
		if err != nil {
			fatal("finding this program", err)
		}
		if p, err := filepath.EvalSymlinks(exe); err == nil {
			exe = p
		}
		logPath := filepath.Join(appDir(), "homellm.log")
		if err := os.MkdirAll(appDir(), 0o755); err != nil {
			fatal("creating "+appDir(), err)
		}
		if err := svc.install(exe, []string{"-config", cfgPath, "-log", logPath}, logPath); err != nil {
			fatal("installing the service", err)
		}
		fmt.Printf("Installed and started. Settings: %s\nLog: %s\n", cfgPath, logPath)
		fmt.Println("Pair a browser: `homellm code`, then Pair a PC on https://homellm.eiuoo.com")
	case "uninstall":
		check("uninstalling the service", svc.uninstall())
		fmt.Println("Removed.")
	case "start":
		check("starting", svc.start())
	case "stop":
		check("stopping", svc.stop())
	case "restart":
		svc.stop()
		check("starting", svc.start())
	case "status":
		s, err := svc.status()
		check("reading the status", err)
		fmt.Println(s)
		fmt.Println("Log:", filepath.Join(appDir(), "homellm.log"))
	default:
		fmt.Fprintln(os.Stderr, "unknown service command:", args[0])
		os.Exit(2)
	}
}

func check(what string, err error) {
	if err != nil {
		fatal(what, err)
	}
}

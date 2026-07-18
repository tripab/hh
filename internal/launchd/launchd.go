// Package launchd manages the hh LaunchAgent (PLAN §7): plist generation,
// bootstrap, and removal. Pure Go — it shells out to launchctl, so it
// compiles everywhere and is a runtime no-op off macOS.
package launchd

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

// Label returns the LaunchAgent label for a username, e.g. dev.alice.hh.
func Label(username string) string {
	// launchd labels are reverse-DNS-ish; strip anything questionable.
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return -1
	}, username)
	if clean == "" {
		clean = "user"
	}
	return "dev." + clean + ".hh"
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Plist renders the LaunchAgent property list: RunAtLoad + KeepAlive so
// launchd restarts the daemon if it dies, ProcessType Background so it is
// scheduled (and throttled) as a background service.
func Plist(label, binPath, logDir string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>daemon</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, esc(label), esc(binPath),
		esc(filepath.Join(logDir, "daemon.log")),
		esc(filepath.Join(logDir, "daemon.err.log")))
}

type paths struct {
	label     string
	plistPath string
	logDir    string
	domain    string // gui/<uid>
}

func resolve() (paths, error) {
	u, err := user.Current()
	if err != nil {
		return paths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return paths{}, err
	}
	label := Label(u.Username)
	return paths{
		label:     label,
		plistPath: filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
		logDir:    filepath.Join(home, "Library", "Logs", "hh"),
		domain:    "gui/" + u.Uid,
	}, nil
}

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Install writes the plist for binPath and bootstraps it. Idempotent: an
// already-running agent is booted out first so the new plist takes effect.
func Install(binPath string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("install requires macOS")
	}
	abs, err := filepath.Abs(binPath)
	if err != nil {
		return err
	}
	p, err := resolve()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.logDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.plistPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p.plistPath, []byte(Plist(p.label, abs, p.logDir)), 0o644); err != nil {
		return err
	}
	// Ignore bootout failure: normally it just means "not loaded yet".
	_ = launchctl("bootout", p.domain+"/"+p.label)
	if err := launchctl("bootstrap", p.domain, p.plistPath); err != nil {
		return err
	}
	fmt.Printf("installed %s (%s)\nlogs: %s\n", p.label, p.plistPath, p.logDir)
	return nil
}

// Uninstall boots the agent out and removes the plist.
func Uninstall() error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("uninstall requires macOS")
	}
	p, err := resolve()
	if err != nil {
		return err
	}
	bootErr := launchctl("bootout", p.domain+"/"+p.label)
	rmErr := os.Remove(p.plistPath)
	if rmErr != nil && !os.IsNotExist(rmErr) {
		return rmErr
	}
	if bootErr != nil && os.IsNotExist(rmErr) {
		// Nothing was loaded and no plist existed — say so instead of erroring.
		fmt.Printf("%s was not installed\n", p.label)
		return nil
	}
	fmt.Printf("uninstalled %s\n", p.label)
	return nil
}

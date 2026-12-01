package notify

import (
	"errors"
	"os"
	"os/exec"
)

// Send shows a desktop notification with notify-send, only when it is
// installed and a graphical session is reachable. Headless installs (systemd
// service, Docker) have neither, so they rely on the warning in the log.
func Send(title, body string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("no graphical session")
	}
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return err
	}
	cmd := exec.Command(path, "--app-name=NetScan", "--urgency=critical", title, body)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

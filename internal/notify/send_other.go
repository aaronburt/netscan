//go:build !windows && !linux

package notify

import "errors"

func Send(title, body string) error {
	return errors.New("notifications not supported on this platform")
}

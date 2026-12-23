//go:build unix

package localinst

import (
	"os/exec"
	"syscall"
	"time"
)

const gracefulStopTimeout = 5 * time.Second

func terminateProcess(command *exec.Cmd, done <-chan struct{}) {
	if command == nil || command.Process == nil {
		return
	}
	_ = command.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(gracefulStopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
		_ = command.Process.Kill()
		<-done
	}
}

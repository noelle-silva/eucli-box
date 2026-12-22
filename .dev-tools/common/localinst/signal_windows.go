//go:build windows

package localinst

import "os/exec"

func terminateProcess(command *exec.Cmd, done <-chan struct{}) {
	if command == nil || command.Process == nil {
		return
	}
	_ = command.Process.Kill()
	<-done
}

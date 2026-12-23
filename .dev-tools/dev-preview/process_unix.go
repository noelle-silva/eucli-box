//go:build unix

package main

import (
	"os/exec"
	"syscall"
	"time"
)

const unixGracefulStopTimeout = 5 * time.Second

func configureBoxCommand(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateProcessTree 在 Unix 下向子进程组发送 SIGTERM，超时后回退 SIGKILL。
func terminateProcessTree(command *exec.Cmd, done <-chan struct{}) {
	if command == nil || command.Process == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}

	pid := command.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	} else {
		_ = command.Process.Signal(syscall.SIGTERM)
	}

	timer := time.NewTimer(unixGracefulStopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
		if pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		} else {
			_ = command.Process.Kill()
		}
		<-done
	}
}

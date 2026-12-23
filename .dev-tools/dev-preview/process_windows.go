//go:build windows

package main

import (
	"os/exec"
	"strconv"
)

func configureBoxCommand(_ *exec.Cmd) {}

// terminateProcessTree 在 Windows 下按 PID 精确结束本次派生子进程及其子进程树。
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
		killTree := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		_ = killTree.Run()
	}
	select {
	case <-done:
		return
	default:
		_ = command.Process.Kill()
		<-done
	}
}

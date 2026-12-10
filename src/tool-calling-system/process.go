package toolcalling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

const toolTerminationWait = 5 * time.Second

type toolProcess struct {
	cmd     *exec.Cmd
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	mu      sync.Mutex
	done    chan struct{}
	exitErr error
}

type toolProcessOutcome struct {
	Stdout       []byte
	Stderr       []byte
	ExitError    error
	FailureKind  string
	FailureError error
}

type toolProcessEvent struct {
	Kind        string
	FailureKind string
	Err         error
	ObservedAt  time.Time
}

const (
	toolEventParentCancelled = "parent_cancelled"
	toolEventWatchdogFailed  = "watchdog_failed"
	toolEventProcessExited   = "process_exited"
)

// startToolProcess launches the tool binary; a non-nil control server injects
// the control channel environment variables into the child.
func startToolProcess(executable string, workdir string, input []byte, control *toolcontrol.Server) (*toolProcess, error) {
	cmd := exec.Command(executable)
	cmd.Dir = workdir
	cmd.Stdin = bytes.NewReader(input)
	process := &toolProcess{cmd: cmd, done: make(chan struct{})}
	cmd.Stdout = &process.stdout
	cmd.Stderr = &process.stderr
	configureToolProcess(cmd)
	if control != nil {
		cmd.Env = replaceEnvironment(os.Environ(), map[string]string{
			"EUCLI_TOOL_CONTROL_ADDR":     control.Address(),
			"EUCLI_TOOL_CONTROL_TOKEN":    control.Token(),
			"EUCLI_TOOL_CONTROL_VERSION":  "1",
			"EUCLI_TOOL_CONTROL_REQUIRED": "1",
		})
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return process, nil
}

func (p *toolProcess) wait() error {
	if p == nil || p.cmd == nil {
		return errors.New("tool process is not initialized")
	}
	err := p.cmd.Wait()
	p.mu.Lock()
	p.exitErr = err
	close(p.done)
	p.mu.Unlock()
	return err
}

func (p *toolProcess) waitForExit(timeout time.Duration) (error, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		p.mu.Lock()
		err := p.exitErr
		p.mu.Unlock()
		return err, true
	case <-timer.C:
		return nil, false
	}
}

func (p *toolProcess) waitDone() <-chan struct{} {
	if p == nil || p.done == nil {
		return nil
	}
	return p.done
}

func (p *toolProcess) terminateTree() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return terminateToolProcessTree(p.cmd.Process.Pid)
}

func (s *system) executeToolProcess(ctx context.Context, toolID string, executable string, workdir string, input []byte, capabilities *capabilitySession, onToolUpdate func(update types.ToolOutputUpdate)) toolProcessOutcome {
	execCtx, execCancel := context.WithCancel(ctx)
	runCtx := &toolRunContext{cancel: execCancel}
	s.registerExecution(toolID, runCtx)
	defer s.unregisterExecution(toolID, runCtx)

	serverConfig := toolcontrol.Config{Timeout: s.config.ToolWatchdogTimeout, PingInterval: s.config.ToolWatchdogPingInterval}
	if onToolUpdate != nil {
		serverConfig.OnOutputUpdate = func(update toolcontrol.OutputUpdate) {
			onToolUpdate(types.ToolOutputUpdate{Bytes: update.Bytes, Preview: update.Preview})
		}
	}
	if capabilities != nil {
		serverConfig.OnCapabilityRequest = capabilities.handle
	}
	control, err := toolcontrol.NewServer(serverConfig)
	if err != nil {
		return toolProcessOutcome{FailureError: err}
	}
	process, err := startToolProcess(executable, workdir, input, control)
	if err != nil {
		_ = control.Close()
		return toolProcessOutcome{FailureError: fmt.Errorf("start tool process: %w", err)}
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- process.wait() }()

	handshakeCtx, handshakeCancel := context.WithTimeout(execCtx, s.config.ToolWatchdogTimeout)
	handshakeCh := make(chan error, 1)
	go func() { handshakeCh <- control.AcceptAndHandshake(handshakeCtx) }()
	event, handshakeOK := waitForHandshake(execCtx, waitCh, handshakeCh)
	handshakeCancel()
	if !handshakeOK {
		return s.finishToolProcess(control, process, event, event.Kind != toolEventProcessExited, false)
	}

	eventCtx, stopEvents := context.WithCancel(context.Background())
	defer stopEvents()
	events := make(chan toolProcessEvent, 4)
	sendEvent := func(event toolProcessEvent) {
		select {
		case events <- event:
		case <-eventCtx.Done():
		}
	}
	go func() {
		waitErr := <-waitCh
		sendEvent(toolProcessEvent{Kind: toolEventProcessExited, Err: waitErr, ObservedAt: time.Now()})
	}()
	go func() {
		select {
		case <-execCtx.Done():
			sendEvent(toolProcessEvent{Kind: toolEventParentCancelled, FailureKind: "user_cancelled", Err: execCtx.Err(), ObservedAt: time.Now()})
		case <-eventCtx.Done():
		}
	}()
	go func() {
		failure, ok := <-control.Watch(execCtx)
		if ok {
			sendEvent(toolProcessEvent{Kind: toolEventWatchdogFailed, FailureKind: string(failure), ObservedAt: time.Now()})
		}
		select {
		case <-process.waitDone():
		case <-time.After(100 * time.Millisecond):
			sendEvent(toolProcessEvent{Kind: toolEventWatchdogFailed, FailureKind: "tool_protocol_failed", ObservedAt: time.Now()})
		case <-eventCtx.Done():
		}
	}()
	for {
		event := <-events
		candidates := []toolProcessEvent{event}
		for {
			select {
			case candidate := <-events:
				candidates = append(candidates, candidate)
			default:
				event = chooseToolProcessEvent(candidates)
				terminate := event.Kind != toolEventProcessExited
				return s.finishToolProcess(control, process, event, terminate, true)
			}
		}
	}
}

func (s *system) registerExecution(toolID string, runCtx *toolRunContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.activeExecutions[toolID]
	if set == nil {
		set = map[*toolRunContext]struct{}{}
		s.activeExecutions[toolID] = set
	}
	set[runCtx] = struct{}{}
}

func (s *system) unregisterExecution(toolID string, runCtx *toolRunContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.activeExecutions[toolID]
	if set == nil {
		return
	}
	delete(set, runCtx)
	if len(set) == 0 {
		delete(s.activeExecutions, toolID)
	}
}

func waitForHandshake(ctx context.Context, waitCh <-chan error, handshakeCh <-chan error) (toolProcessEvent, bool) {
	for {
		if ctx.Err() != nil {
			return toolProcessEvent{Kind: toolEventParentCancelled, FailureKind: "user_cancelled", Err: ctx.Err(), ObservedAt: time.Now()}, false
		}
		select {
		case waitErr := <-waitCh:
			return toolProcessEvent{Kind: toolEventProcessExited, Err: waitErr, ObservedAt: time.Now()}, false
		case err := <-handshakeCh:
			if err == nil {
				return toolProcessEvent{}, true
			}
			return toolProcessEvent{Kind: toolEventWatchdogFailed, FailureKind: "tool_protocol_failed", Err: err, ObservedAt: time.Now()}, false
		case <-ctx.Done():
			return toolProcessEvent{Kind: toolEventParentCancelled, FailureKind: "user_cancelled", Err: ctx.Err(), ObservedAt: time.Now()}, false
		}
	}
}

func (s *system) finishToolProcess(control *toolcontrol.Server, process *toolProcess, event toolProcessEvent, terminate bool, handshakeCompleted bool) toolProcessOutcome {
	if control != nil {
		_ = control.Close()
	}
	terminationError, waitErr := settleToolProcessTermination(process, event, terminate)
	process.mu.Lock()
	stdout := append([]byte(nil), process.stdout.Bytes()...)
	stderr := append([]byte(nil), process.stderr.Bytes()...)
	process.mu.Unlock()
	outcome := toolProcessOutcome{Stdout: stdout, Stderr: stderr, ExitError: waitErr, FailureKind: event.FailureKind}
	if terminationError != "" {
		outcome.FailureError = errors.New(terminationError)
	}
	applyProtocolFailure(&outcome, event, control, handshakeCompleted, waitErr)
	applyEventFailure(&outcome, event, stderr)
	return outcome
}

// settleToolProcessTermination 在需要时终止进程树并等待退出，返回终止错误文本与退出错误。
func settleToolProcessTermination(process *toolProcess, event toolProcessEvent, terminate bool) (string, error) {
	if event.Kind == toolEventProcessExited {
		return "", event.Err
	}
	if !terminate {
		return "", nil
	}
	terminationError := ""
	if err := process.terminateTree(); err != nil {
		terminationError = err.Error()
	}
	waitErr, exited := process.waitForExit(toolTerminationWait)
	if exited {
		return "", waitErr
	}
	if terminationError == "" {
		terminationError = "process did not exit after termination"
	}
	return terminationError, waitErr
}

// applyProtocolFailure 按事件与握手状态补齐协议层失败事实。
func applyProtocolFailure(outcome *toolProcessOutcome, event toolProcessEvent, control *toolcontrol.Server, handshakeCompleted bool, waitErr error) {
	if event.Kind == toolEventProcessExited && event.FailureKind == "" && control != nil && !handshakeCompleted && waitErr == nil {
		outcome.FailureKind = "tool_protocol_failed"
		if outcome.FailureError == nil {
			if cause := reportedToolFailure(outcome.Stdout); cause != "" {
				outcome.FailureError = errors.New(cause)
			}
		}
	}
	if event.Kind == toolEventWatchdogFailed && outcome.FailureKind == "" {
		outcome.FailureKind = "tool_protocol_failed"
	}
}

// applyEventFailure 把标准错误输出与事件错误并入已判定失败的结局。
func applyEventFailure(outcome *toolProcessOutcome, event toolProcessEvent, stderr []byte) {
	if outcome.FailureKind == "" {
		return
	}
	if stderrText := strings.TrimSpace(string(stderr)); stderrText != "" {
		outcome.FailureError = errors.Join(outcome.FailureError, errors.New(stderrText))
	}
	if event.Err != nil {
		outcome.FailureError = errors.Join(outcome.FailureError, event.Err)
	}
}

// reportedToolFailure 从工具在控制通道握手完成前输出的 ToolExecutionOutput
// 中提取工具自己报告的失败原因；解析失败或工具未报告失败时返回空串。
// 工具在握手前失败退出时，其 stdout 携带的错误才是真实原因，不能被协议误报吞掉。
func reportedToolFailure(stdout []byte) string {
	payload := bytes.TrimSpace(stdout)
	if len(payload) == 0 {
		return ""
	}
	var output types.ToolExecutionOutput
	if err := json.Unmarshal(payload, &output); err != nil {
		return ""
	}
	if output.Status == types.ToolStatusSuccess {
		return ""
	}
	if message := strings.TrimSpace(output.Error); message != "" {
		return message
	}
	return strings.TrimSpace(output.Content)
}

func chooseToolProcessEvent(events []toolProcessEvent) toolProcessEvent {
	if len(events) == 0 {
		return toolProcessEvent{}
	}
	copyEvents := append([]toolProcessEvent(nil), events...)
	sort.SliceStable(copyEvents, func(i, j int) bool {
		if copyEvents[i].ObservedAt.Equal(copyEvents[j].ObservedAt) || copyEvents[i].ObservedAt.Sub(copyEvents[j].ObservedAt) < time.Millisecond && copyEvents[j].ObservedAt.Sub(copyEvents[i].ObservedAt) < time.Millisecond {
			return eventPriority(copyEvents[i].Kind) > eventPriority(copyEvents[j].Kind)
		}
		return copyEvents[i].ObservedAt.Before(copyEvents[j].ObservedAt)
	})
	return copyEvents[0]
}

func eventPriority(kind string) int {
	switch kind {
	case toolEventParentCancelled:
		return 4
	case toolEventWatchdogFailed:
		return 3
	case toolEventProcessExited:
		return 1
	default:
		return 0
	}
}

func replaceEnvironment(base []string, replacements map[string]string) []string {
	result := make([]string, 0, len(base)+len(replacements))
	for _, item := range base {
		key, _, ok := strings.Cut(item, "=")
		if !ok {
			result = append(result, item)
			continue
		}
		matched := false
		for replacementKey := range replacements {
			if strings.EqualFold(key, replacementKey) {
				matched = true
				break
			}
		}
		if !matched {
			result = append(result, item)
		}
	}
	for key, value := range replacements {
		result = append(result, key+"="+value)
	}
	return result
}

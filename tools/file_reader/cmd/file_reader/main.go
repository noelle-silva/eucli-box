package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"

	filereader "eucli-box/tools/file_reader/internal/filereader"
	"eucli-box/tools/file_reader/internal/toolcontrol"
	"eucli-box/tools/file_reader/internal/types"
)

func main() {
	output, client, cancel, serveDone := runWithControl()
	encoder := json.NewEncoder(os.Stdout)
	if err := encoder.Encode(output); err != nil {
		cancel()
		if client != nil {
			_ = client.Close()
		}
		os.Exit(1)
	}
	cancel()
	if client != nil {
		_ = client.Close()
	}
	if serveDone != nil {
		<-serveDone
	}
}

func run() types.ToolExecutionOutput {
	output, client, cancel, serveDone := runWithControl()
	cancel()
	if client != nil {
		_ = client.Close()
	}
	if serveDone != nil {
		<-serveDone
	}
	return output
}

func runWithControl() (types.ToolExecutionOutput, *toolcontrol.Client, context.CancelFunc, <-chan struct{}) {
	noopCancel := func() {}
	payload, err := io.ReadAll(os.Stdin)
	if err != nil {
		return failedOutput("failed to read tool input", err), nil, noopCancel, nil
	}
	var input types.ToolExecutionInput
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return failedOutput("failed to decode tool input", err), nil, noopCancel, nil
	}
	if input.RequestKind == migrationRequestKind {
		migrationCtx, migrationCancel := toolcontrol.ExecutionContext(input.TimeoutMs)
		defer migrationCancel()
		return runDataMigration(migrationCtx, input), nil, noopCancel, nil
	}

	// 控制通道生命周期与搜索业务超时解耦：
	// 搜索超时在 filereader 内部优雅收敛并返回部分结果，避免控制通道同时断开触发协议误报。
	controlCtx, controlCancel := context.WithCancel(context.Background())
	client, err := toolcontrol.AdoptControl(controlCtx)
	if err != nil {
		controlCancel()
		return toolcontrol.ControlFailedOutput(err), nil, noopCancel, nil
	}
	var serveDone <-chan struct{}
	if client != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = client.Serve(controlCtx)
		}()
		serveDone = done
	}
	return filereader.Execute(controlCtx, input), client, controlCancel, serveDone
}

func failedOutput(message string, err error) types.ToolExecutionOutput {
	errorMessage := message
	if err != nil {
		errorMessage = message + ": " + err.Error()
	}
	return types.ToolExecutionOutput{
		Status:  types.ToolStatusFailed,
		Content: errorMessage,
		Error:   errorMessage,
		Metadata: map[string]any{
			"error": errorMessage,
		},
	}
}

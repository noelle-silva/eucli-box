package providerplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"

	"eucli-box/pkg/types"
)

const pluginDataMigrationFlag = "--data-migration"

func (s *system) migratePluginData(executable string, directory string, dataDirectory string) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.migrationTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, pluginDataMigrationFlag, dataDirectory)
	cmd.Dir = directory
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := "provider plugin data migration failed: " + err.Error()
		if stderrText := strings.TrimSpace(stderr.String()); stderrText != "" {
			message += ": " + stderrText
		}
		return pluginExecutionFailed(message, err)
	}
	var result struct {
		Status         string `json:"status"`
		MigrationState string `json:"migrationState"`
		Error          string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &result); err != nil {
		return pluginExecutionFailed("provider plugin data migration output is not valid json", err)
	}
	if result.Status != "success" {
		message := strings.TrimSpace(result.Error)
		if message == "" {
			message = "status " + result.Status
		}
		return pluginExecutionFailed("provider plugin data migration failed: "+message, nil)
	}
	switch result.MigrationState {
	case types.DataMigrationStateDataUnchanged, types.DataMigrationStateMigrated:
		return nil
	case types.DataMigrationStateRecovered:
		return pluginExecutionFailed("provider plugin data migration did not complete; data was restored to its previous version", nil)
	default:
		return pluginExecutionFailed("provider plugin data migration returned an unknown state: "+result.MigrationState, nil)
	}
}

package providerplugin

import apperrors "eucli-box/pkg/errors"

const systemName = "provider-plugin-system"

func pluginInvalid(message string, cause error) error {
	return apperrors.Wrap(systemName, "provider_plugin.invalid_request", message, cause)
}

func pluginReadFailed(message string, cause error) error {
	return apperrors.Wrap(systemName, "provider_plugin.read_failed", message, cause)
}

func pluginWriteFailed(message string, cause error) error {
	return apperrors.Wrap(systemName, "provider_plugin.write_failed", message, cause)
}

func pluginExecutionFailed(message string, cause error) error {
	return apperrors.Wrap(systemName, "provider_plugin.execution_failed", message, cause)
}

func pluginExecutionInvalid(message string, cause error) error {
	return apperrors.Wrap(systemName, "provider_plugin.execution_invalid", message, cause)
}

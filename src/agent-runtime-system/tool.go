package agentruntime

import (
	"eucli-box/pkg/utils"
)

func newRuntimeID(prefix string) string {
	return utils.NewID(prefix)
}

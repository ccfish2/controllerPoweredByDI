package helpers

import (
	"os"

	ginkgoext "github.com/ccfish2/controllerPoweredByDI/operator/test/ginkgo-ext"
)

var (
	SSHMetaLogs = ginkgoext.NewWriter(os.Stdout)
)

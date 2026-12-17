package networkpolicy

import (
	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"google.golang.org/grpc"
)

func registerControlServer(server *grpc.Server, implementation *ControlServer) {
	sharednp.RegisterNodeAgentControlServer(server, implementation)
}

// internal/handler/grpc/module.go
package grpc

import (
	"go.uber.org/fx"

	impb "github.com/webitel/im-delivery-service/gen/go/delivery/v1"
	grpcsrv "github.com/webitel/im-delivery-service/infra/server/grpc"
	grpcmarshaller "github.com/webitel/im-delivery-service/internal/handler/marshaller/gprc"
)

var Module = fx.Module("delivery-grpc",
	fx.Provide(
		grpcmarshaller.New,
		NewDeliveryHandler,
		NewVoipLocationHandler,
	),
	fx.Invoke(RegisterDeliveryServices),
)

func RegisterDeliveryServices(
	server *grpcsrv.Server,
	service *DeliveryHandler,
) {
	impb.RegisterDeliveryServer(server.Server, service)

	// [VOIP] voip.v1.Location is NOT registered (yet): the VoIP PUSH is driven by
	// the OpenSIPS E_IM_PUSH_* events (amqp) ; no gRPC caller. When there is one:
	// add `voip *VoipLocationHandler` to the params and uncomment ; service-to-service
	// ONLY (NOT to be exposed via im-gateway-service).
	//
	// voippb.RegisterLocationServer(server.Server, voip)
}

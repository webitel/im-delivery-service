package push

import (
	"log/slog"

	"go.uber.org/fx"

	imadmin "github.com/webitel/im-delivery-service/infra/client/im-admin"
	"github.com/webitel/im-delivery-service/infra/push"
	"github.com/webitel/im-delivery-service/infra/push/apns"
	"github.com/webitel/im-delivery-service/infra/push/fcm"
	"github.com/webitel/im-delivery-service/infra/push/web"
	"github.com/webitel/im-delivery-service/internal/service"
)

// [PUSH_INFRASTRUCTURE_MODULE]
// ---------------------------------------------------------------------------------
// [LOGIC]
// - Collects specific push drivers (FCM, APNS) into a MultiProvider.
// - Webhook is now a generic utility used INTERNALLY by drivers for debugging.
// ---------------------------------------------------------------------------------
var Module = fx.Module("push_infrastructure",
	fx.Provide(
		// [CORE_ORCHESTRATOR]
		// Combines all registered drivers into a single service.PushProvider interface.
		fx.Annotate(
			push.NewMultiProvider,
			fx.ParamTags(``, `group:"push_drivers"`),
			fx.As(new(service.PushProvider)),
		),

		// [DRIVERS] single instances: the regular and the VoIP PUSH share the
		// per-App APNs / FCM clients (connections).
		func(log *slog.Logger) *fcm.Provider { return fcm.NewProvider(log) },
		func(log *slog.Logger) *apns.Provider { return apns.NewProvider(log) },

		// [FCM_DRIVER]
		// Registered as a member of "push_drivers" group.
		fx.Annotate(
			func(p *fcm.Provider) push.Provider { return p },
			fx.ResultTags(`group:"push_drivers"`),
		),

		// [APNS_DRIVER]
		// Registered as a member of "push_drivers" group.
		fx.Annotate(
			func(p *apns.Provider) push.Provider { return p },
			fx.ResultTags(`group:"push_drivers"`),
		),

		// [WEB_DRIVER]
		fx.Annotate(
			func(log *slog.Logger, admin *imadmin.Client) push.Provider {
				return web.NewProvider(log).WithPublicOnly().WithKeys(admin)
			},
			fx.ResultTags(`group:"push_drivers"`),
		),

		// [VOIP_DRIVERS] by the device token type (model.VoipDevice.PushType).
		func(f *fcm.Provider, a *apns.Provider) map[string]service.VoipSender {
			return map[string]service.VoipSender{
				fcm.Name:  f,
				apns.Name: a,
			}
		},
	),
)

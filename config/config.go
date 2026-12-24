package config

import (
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/pflag"

	"github.com/webitel/webitel-go-kit/appconfig"
)

type Config struct {
	Service  ServiceConfig      `mapstructure:"service"`
	Log      appconfig.Log      `mapstructure:"log"`
	Postgres appconfig.Postgres `mapstructure:"postgres"`
	Redis    appconfig.Redis    `mapstructure:"redis"`
	Consul   appconfig.Consul   `mapstructure:"consul"`
	Pubsub   appconfig.Pubsub   `mapstructure:"pubsub"`
	Delivery DeliveryConfig     `mapstructure:"delivery"`
	Voip     VoipConfig         `mapstructure:"voip"`
	Profiler appconfig.Profiler `mapstructure:"profiler"`
}

// DeliveryConfig holds delivery-specific push/ack settings.
type DeliveryConfig struct {
	EnablePush bool          `mapstructure:"enable_push"`
	AckTimeout time.Duration `mapstructure:"ack_timeout"`
}

// VoipConfig holds the VoIP PUSH (incoming calls) settings ; see docs/voip-push-plan.md.
type VoipConfig struct {
	// Enabled : consume the OpenSIPS E_IM_PUSH_* events.
	Enabled bool `mapstructure:"enabled"`
	// Exchange (topic) the OpenSIPS (event_rabbitmq) publishes the events to.
	Exchange string `mapstructure:"exchange"`
	// RoutingKey of the E_IM_PUSH_ORIGINATE / E_IM_PUSH_CANCEL events.
	RoutingKey string `mapstructure:"routing_key"`
	// Queue : shared (durable) by all the nodes: each event is consumed once.
	Queue string `mapstructure:"queue"`
	// DeviceTimeout bounds the PUSH send to a single device (the FCM SDK retries until the deadline).
	DeviceTimeout time.Duration `mapstructure:"device_timeout"`
	// IdempotencyTTL is kept for a call_id over the ring timeout.
	IdempotencyTTL time.Duration `mapstructure:"idempotency_ttl"`
	// MaxVarSize : the [var] payload size limit, bytes ; APNs / FCM ~4KB total.
	MaxVarSize int `mapstructure:"max_var_size"`
	// Consumers : the concurrent events consumers (channels, prefetch 1) on the node ;
	// the event retried does NOT block the others. I/O bound: NOT less than 4.
	Consumers int `mapstructure:"consumers"`
	// RetryWindow : the event (transient failure) retried by the node for, at most ;
	// then NACK (requeue: any node) unless stale.
	RetryWindow time.Duration `mapstructure:"retry_window"`
}

type ServiceConfig struct {
	Addr       string             `mapstructure:"addr"`
	HTTPAddr   string             `mapstructure:"http_addr"`
	Connection appconfig.GRPCConn `mapstructure:"conn"`
}

// LoadConfig loads the full configuration required by the server.
func LoadConfig() (*Config, error) {
	loader := appconfig.NewLoader(appconfig.Sections{
		Log:      true,
		Postgres: true,
		Redis:    true,
		Consul:   true,
		Pubsub:   true,
		Profiler: true,
	})
	loader.RegisterFlags(pflag.CommandLine)
	registerServiceFlags()
	// postgres, redis and pubsub secrets are marked by NewLoader.
	loader.MarkSecretPath(appconfig.GRPCConnSecretPaths("service.conn")...)
	pflag.Parse()

	cfg := &Config{}
	if err := loader.Load(pflag.CommandLine, cfg); err != nil {
		return nil, err
	}

	loader.Watch(func(e fsnotify.Event) {
		slog.Info("config file changed", "name", e.Name)

		newCfg := &Config{}
		if err := loader.Viper().Unmarshal(newCfg); err != nil {
			slog.Error("config reload: unmarshal failed", "error", err)

			return
		}

		if err := newCfg.validate(); err != nil {
			slog.Error("config reload: validation failed", "error", err)

			return
		}

		*cfg = *newCfg

		slog.Info("config reloaded")
	})

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func registerServiceFlags() {
	pflag.String("service.addr", "localhost:8080", "gRPC listen address")
	pflag.String("service.http_addr", ":8081", "HTTP/WS listen address")
	appconfig.RegisterGRPCConnFlags(pflag.CommandLine, "service.conn", true)

	pflag.Bool("delivery.enable_push", false, "Enable push notifications if delivery fails")
	pflag.Duration("delivery.ack_timeout", 10*time.Second, "Timeout to wait for client ACK before pushing")

	pflag.Bool("voip.enabled", false, "Enable VoIP PUSH (incoming calls): consume the OpenSIPS E_IM_PUSH_* events")
	pflag.String("voip.exchange", "opensips", "VoIP PUSH events exchange (topic) ; OpenSIPS event_rabbitmq")
	pflag.String("voip.routing_key", "im.voip.push", "VoIP PUSH events routing key")
	pflag.String("voip.queue", "im-delivery.voip.push.v1", "VoIP PUSH events queue ; shared by all the nodes")
	pflag.Duration("voip.device_timeout", 5*time.Second, "VoIP PUSH send timeout per device")
	pflag.Duration("voip.idempotency_ttl", 30*time.Second, "VoIP PUSH call_id idempotency TTL over the ring timeout")
	pflag.Int("voip.max_var_size", 1024, "VoIP PUSH [var] payload size limit, bytes")
	pflag.Int("voip.consumers", max(4, runtime.NumCPU()), "VoIP PUSH events consumers per node ; default: max(4, CPUs)")
	pflag.Duration("voip.retry_window", 30*time.Second, "VoIP PUSH event retry (backoff) window per node ; then requeued")
}

func (c *Config) validate() error {
	if c.Service.Addr == "" {
		return fmt.Errorf("config: service.addr is required")
	}

	if err := appconfig.ValidateGRPCConn("service.conn", c.Service.Connection); err != nil {
		return err
	}

	if c.Log.Level == "" {
		c.Log.Level = "info"
	}

	if c.Postgres.DSN == "" {
		return errors.New("config: postgres.dsn is required (use --postgres.dsn, POSTGRES_DSN, POSTGRES_DSN_FILE or a postgres.dsn systemd credential)")
	}

	if err := c.Voip.validate(); err != nil {
		return err
	}

	if c.Redis.Addr == "" {
		return fmt.Errorf("config: redis.addr is required")
	}

	if c.Consul.Addr == "" {
		return fmt.Errorf("config: consul.addr is required")
	}

	if c.Pubsub.URL == "" {
		return errors.New("config: pubsub.url is required (use --pubsub.url, PUBSUB_URL, PUBSUB_URL_FILE or a pubsub.url systemd credential)")
	}

	if !strings.HasPrefix(c.Pubsub.URL, "amqp://") && !strings.HasPrefix(c.Pubsub.URL, "amqps://") {
		return fmt.Errorf("config: pubsub.url must start with amqp:// or amqps://")
	}

	return nil
}

func (c *VoipConfig) validate() error {
	if !c.Enabled {
		return nil
	}

	if c.Exchange == "" || c.RoutingKey == "" || c.Queue == "" {
		return errors.New("config: voip.exchange, voip.routing_key and voip.queue are required")
	}

	if c.DeviceTimeout <= 0 {
		return errors.New("config: voip.device_timeout must be positive")
	}

	if c.Consumers <= 0 {
		return errors.New("config: voip.consumers must be positive")
	}

	if c.RetryWindow <= 0 {
		return errors.New("config: voip.retry_window must be positive")
	}

	return nil
}

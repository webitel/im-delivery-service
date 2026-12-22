package amqp

import (
	"fmt"

	"github.com/ThreeDotsLabs/watermill"
	"github.com/ThreeDotsLabs/watermill-amqp/v3/pkg/amqp"
	"github.com/ThreeDotsLabs/watermill/message"
	amqpgo "github.com/rabbitmq/amqp091-go"

	"github.com/webitel/im-delivery-service/infra/pubsub/factory"
)

type Factory struct {
	url    string
	logger watermill.LoggerAdapter
}

func NewFactory(url string, logger watermill.LoggerAdapter) (*Factory, error) {
	return &Factory{
		url:    url,
		logger: logger,
	}, nil
}

// BuildSubscriber creates a new AMQP subscriber with specific queue topology
// infra/pubsub/factory/amqp/factory.go

func (f *Factory) BuildSubscriber(name string, subConfig *factory.SubscriberConfig) (message.Subscriber, error) {
	if subConfig == nil {
		return nil, fmt.Errorf("no subscriber configured")
	}

	conf := amqp.Config{
		Connection: amqp.ConnectionConfig{
			AmqpURI: f.url,
		},
		Marshaler: amqp.DefaultMarshaler{},
		Exchange: amqp.ExchangeConfig{
			GenerateName: func(s string) string {
				return subConfig.Exchange.Name
			},
			Type:    subConfig.Exchange.Type,
			Durable: subConfig.Exchange.Durable,
		},
		Queue: amqp.QueueConfig{
			GenerateName: func(s string) string {
				return subConfig.Queue
			},
			Durable:    subConfig.DurableQueue,
			AutoDelete: subConfig.AutoDeleteQueue,
			Exclusive:  subConfig.ExclusiveQueue,
			Arguments:  subConfig.QueueArgs,
		},
		QueueBind: amqp.QueueBindConfig{
			GenerateRoutingKey: func(s string) string {
				return subConfig.RoutingKey
			},
		},
		Consume: amqp.ConsumeConfig{
			Consumer:  name,
			Exclusive: subConfig.ExclusiveConsumer,
			Qos:       amqp.QosConfig{PrefetchCount: subConfig.Prefetch},
		},
		Publish: amqp.PublishConfig{
			GenerateRoutingKey: func(s string) string {
				return s
			},
		},
		TopologyBuilder: &amqp.DefaultTopologyBuilder{},
	}

	if subConfig.Exchange.Passive {
		conf.TopologyBuilder = passiveExchangeTopology{}
	}

	return amqp.NewSubscriber(conf, f.logger)
}

// passiveExchangeTopology declares the queue and binds it, but only checks the
// exchange exists (ExchangeDeclarePassive): the exchange is NOT ours.
type passiveExchangeTopology struct{}

var _ amqp.TopologyBuilder = passiveExchangeTopology{}

func (passiveExchangeTopology) ExchangeDeclare(channel *amqpgo.Channel, exchangeName string, config amqp.Config) error {
	return channel.ExchangeDeclarePassive(
		exchangeName,
		config.Exchange.Type,
		config.Exchange.Durable,
		config.Exchange.AutoDeleted,
		config.Exchange.Internal,
		config.Exchange.NoWait,
		config.Exchange.Arguments,
	)
}

// BuildTopology : as amqp.DefaultTopologyBuilder does, but the exchange is passive.
func (b passiveExchangeTopology) BuildTopology(channel *amqpgo.Channel, params amqp.BuildTopologyParams, config amqp.Config, logger watermill.LoggerAdapter) error {
	if _, err := channel.QueueDeclare(
		params.QueueName,
		config.Queue.Durable,
		config.Queue.AutoDelete,
		config.Queue.Exclusive,
		config.Queue.NoWait,
		config.Queue.Arguments,
	); err != nil {
		return fmt.Errorf("cannot declare queue: %w", err)
	}

	if params.ExchangeName == "" {
		return nil
	}

	if err := b.ExchangeDeclare(channel, params.ExchangeName, config); err != nil {
		return fmt.Errorf("exchange %q (passive): %w", params.ExchangeName, err)
	}

	if err := channel.QueueBind(
		params.QueueName,
		params.RoutingKey,
		params.ExchangeName,
		config.QueueBind.NoWait,
		config.QueueBind.Arguments,
	); err != nil {
		return fmt.Errorf("cannot bind queue: %w", err)
	}

	return nil
}

// BuildPublisher creates a new AMQP publisher
func (f *Factory) BuildPublisher(pubConfig *factory.PublisherConfig) (message.Publisher, error) {
	conf := amqp.Config{
		Connection: amqp.ConnectionConfig{
			AmqpURI: f.url,
		},
		Marshaler: amqp.DefaultMarshaler{},
		Exchange: amqp.ExchangeConfig{
			GenerateName: func(s string) string {
				return pubConfig.Exchange.Name
			},
			Type:    pubConfig.Exchange.Type,
			Durable: pubConfig.Exchange.Durable,
		},
		TopologyBuilder: &amqp.DefaultTopologyBuilder{},
		Publish: amqp.PublishConfig{
			GenerateRoutingKey: func(s string) string {
				return s
			},
		},
	}

	return amqp.NewPublisher(conf, f.logger)
}

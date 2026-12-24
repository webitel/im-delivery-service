package pubsub

import (
	"github.com/ThreeDotsLabs/watermill/message"

	infrapubsub "github.com/webitel/im-delivery-service/infra/pubsub"
	"github.com/webitel/im-delivery-service/infra/pubsub/factory"
)

type SubscriberProvider struct {
	factory factory.Factory
}

func NewSubscriberProvider(p infrapubsub.Provider) *SubscriberProvider {
	return &SubscriberProvider{factory: p.GetFactory()}
}

// Build creates a subscriber with a temporary unique queue for fan-out messaging
func (sp *SubscriberProvider) Build(queue, exchange, routingKey string) (message.Subscriber, error) {
	// [STRATEGY] We use Exclusive + AutoDelete for per-node unique queues.
	// This allows every instance of delivery-service to receive a copy of the message.
	return sp.factory.BuildSubscriber("im-delivery-service", &factory.SubscriberConfig{
		Exchange: factory.ExchangeConfig{
			Name:    exchange,
			Type:    "topic",
			Durable: true,
		},
		Queue:      queue,
		RoutingKey: routingKey,

		// [NODE_SPECIFIC_SETTINGS]
		DurableQueue:      false, // Temporary queue, do not persist on broker restart
		AutoDeleteQueue:   true,  // Delete queue automatically when node disconnects
		ExclusiveQueue:    true,  // Ensure no other node attaches to this specific queue
		ExclusiveConsumer: true,  // Single consumer per channel
	})
}

// BuildShared creates a subscriber of the queue shared by all the nodes (competing
// consumers): each message is consumed ONCE, by any node ; survives the node restart.
// The exchange is passive: NOT declared, owned by the publisher (e.g. OpenSIPS).
// [args] : the queue arguments (e.g. x-message-ttl, x-expires) ; NOT changeable once declared.
func (sp *SubscriberProvider) BuildShared(queue, exchange, routingKey string, args map[string]any) (message.Subscriber, error) {
	return sp.factory.BuildSubscriber("im-delivery-service", &factory.SubscriberConfig{
		Exchange: factory.ExchangeConfig{
			Name:    exchange,
			Type:    "topic",
			Durable: true,
			Passive: true,
		},
		Queue:      queue,
		RoutingKey: routingKey,

		// [SHARED_SETTINGS]
		DurableQueue:      true,
		AutoDeleteQueue:   false,
		ExclusiveQueue:    false,
		ExclusiveConsumer: false,
		Prefetch:          1, // the event retried (backoff) does NOT hold the others
		QueueArgs:         args,
	})
}

package async

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/safedep/dry/log"
)

type NatsMessagingConfig struct {
	NatsURL string

	// Enable NATS JetStream support
	// for consumers
	StreamListener bool

	// The name of the stream to create at NATs
	StreamName string

	// The name of the consumer to create at NATs
	// for consuming from the stream
	StreamListenerName string

	// Maximum number of messages to keep in the stream
	StreamMaxMessages int64

	// Stream listener callback timeout
	StreamListenerCallbackTimeout time.Duration

	// Stream listener acknowledgement wait time
	StreamListenerAckWait time.Duration

	// Maximum number of deliveries for the stream when
	// callback is not acknowledged
	StreamMaxDeliveries int
}

const (
	natsJetStreamMaxMessages            = 100000
	natsJetStreamMaxMessagesHardLimit   = 1000000
	natsJetStreamAckWait                = 30 * time.Second
	natsJetStreamMaxDeliveries          = 5
	natsJetStreamMaxDeliveriesHardLimit = 100
)

type natsMessaging struct {
	config NatsMessagingConfig
	conn   *nats.Conn
}

func NewNatsMessagingService(config NatsMessagingConfig) (MessagingService, error) {
	if config.NatsURL == "" {
		config.NatsURL = os.Getenv("NATS_URL")

		if config.NatsURL == "" {
			config.NatsURL = nats.DefaultURL
		}
	}

	if config.StreamMaxDeliveries > natsJetStreamMaxDeliveriesHardLimit {
		return nil, fmt.Errorf("StreamMaxDeliveries cannot exceed %d", natsJetStreamMaxDeliveriesHardLimit)
	}

	servers := redactNatsURL(config.NatsURL)
	log.Infof("Connecting to NATS server at %s", servers)

	conn, err := nats.Connect(config.NatsURL,
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(1*time.Second))

	if err != nil {
		return nil, err
	}

	err = conn.Flush()
	if err != nil {
		return nil, err
	}

	rtt, err := conn.RTT()
	if err != nil {
		return nil, err
	}

	log.Infof("Connected to NATS server at %s. RTT: %v", servers, rtt)

	return &natsMessaging{
		config: config,
		conn:   conn,
	}, nil
}

// redactNatsURL returns the comma-separated server list of a NATS URL without
// the user info of each server, so that a log line holds no credential.
func redactNatsURL(urls string) string {
	var servers []string
	for _, s := range strings.Split(urls, ",") {
		s = strings.TrimSuffix(strings.TrimSpace(s), "/")
		if s != "" {
			servers = append(servers, redactNatsServer(s))
		}
	}
	return strings.Join(servers, ",")
}

// redactNatsServer keeps only the scheme and the host of server. A server that
// has a path, a query or a fragment becomes "<redacted>". A "/", "?" or "#" in a
// password splits the URL before the "@", and a part of the password then
// shows in the host or the path.
func redactNatsServer(server string) string {
	const redacted = "<redacted>"

	// nats.Connect adds the scheme to a server without one, as in
	// "user:pass@host:4222". Without it, url.Parse reads "user" as the scheme.
	hasScheme := strings.Contains(server, "://")
	if !hasScheme {
		server = "nats://" + server
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return redacted
	}
	if !hasScheme {
		return u.Host
	}
	return u.Scheme + "://" + u.Host
}

func NewNatsRequestResponseService(config NatsMessagingConfig) (AsyncRequestResponseService, error) {
	messagingService, err := NewNatsMessagingService(config)
	if err != nil {
		return nil, err
	}

	natsMessagingService := messagingService.(*natsMessaging)
	return natsMessagingService, nil
}

func NewNatsRpcClient(config NatsMessagingConfig) (AsyncRpcClient, error) {
	messagingService, err := NewNatsMessagingService(config)
	if err != nil {
		return nil, err
	}

	natsMessagingService := messagingService.(*natsMessaging)
	return natsMessagingService, nil
}

func (n *natsMessaging) Call(ctx context.Context, topic string,
	data []byte, timeout time.Duration) ([]byte, error) {
	return n.Request(ctx, topic, data, timeout)
}

func (n *natsMessaging) Close() error {
	n.conn.Close()
	return nil
}

func (n *natsMessaging) Publish(_ context.Context, topic string, data []byte) error {
	return n.conn.Publish(topic, data)
}

func (n *natsMessaging) PublishWithHeaders(_ context.Context, topic string, data []byte, headers map[string][]string) error {
	h := make(nats.Header)
	for key, values := range headers {
		for _, v := range values {
			h.Add(key, v)
		}
	}

	msg := &nats.Msg{
		Subject: topic,
		Data:    data,
		Header:  h,
	}
	return n.conn.PublishMsg(msg)
}

func (n *natsMessaging) Request(_ context.Context,
	topic string, data []byte, timeout time.Duration) ([]byte, error) {
	res, err := n.conn.Request(topic, data, timeout)
	if err != nil {
		return nil, err
	}

	return res.Data, nil
}

func (n *natsMessaging) QueueSubscribe(ctx context.Context, topic string, queue string, callback MessageHandler) error {
	if n.config.StreamListener {
		return n.queueSubscribeJetStream(ctx, topic, queue, callback)
	} else {
		return n.queueSubscribeNats(ctx, topic, queue, callback)
	}
}

func (n *natsMessaging) queueSubscribeNats(ctx context.Context, topic string, queue string, callback MessageHandler) error {
	sub, err := n.conn.QueueSubscribe(topic, queue, func(m *nats.Msg) {
		err := callback(context.Background(), m.Data, MessageExtra{
			Subject: m.Subject,
			ReplyTo: m.Reply,
			Headers: m.Header,
		})

		if err != nil {
			log.Errorf("Error processing message by callback handler: %v", err)
		}
	})

	if err != nil {
		return fmt.Errorf("error subscribing to NATS queue: %v", err)
	}

	defer func() {
		err := sub.Unsubscribe()
		if err != nil {
			log.Errorf("Error unsubscribing from NATS queue: %v", err)
		}
	}()

	<-ctx.Done()
	return fmt.Errorf("context cancelled: %v", ctx.Err())
}

func (n *natsMessaging) queueSubscribeJetStream(ctx context.Context, topic string, _ string, callback MessageHandler) error {
	if n.config.StreamName == "" {
		return fmt.Errorf("StreamName is required when StreamListener is enabled")
	}

	if n.config.StreamMaxMessages > natsJetStreamMaxMessagesHardLimit {
		return fmt.Errorf("StreamMaxMessages cannot exceed %d", natsJetStreamMaxMessagesHardLimit)
	}

	js, err := jetstream.New(n.conn)
	if err != nil {
		return fmt.Errorf("error creating JetStream context: %v", err)
	}

	// We will set limits to ensure we do not end up using unbounded
	// storage for the stream
	config := jetstream.StreamConfig{
		Name:           n.config.StreamName,
		Subjects:       []string{topic},
		Storage:        jetstream.FileStorage,
		Retention:      jetstream.LimitsPolicy,
		ConsumerLimits: jetstream.StreamConsumerLimits{},
		MaxMsgs:        natsJetStreamMaxMessages,
	}

	if n.config.StreamMaxMessages > 0 {
		config.MaxMsgs = n.config.StreamMaxMessages
	}

	stream, err := js.CreateStream(ctx, config)
	if err != nil {
		if err == jetstream.ErrStreamNameAlreadyInUse {
			stream, err = js.Stream(ctx, n.config.StreamName)
			if err != nil {
				return fmt.Errorf("error loading JetStream stream: %v", err)
			}
		} else {
			return fmt.Errorf("error creating JetStream stream: %v", err)
		}
	}

	ackWait := n.config.StreamListenerAckWait
	if ackWait == 0 {
		ackWait = natsJetStreamAckWait
	}

	consumer, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Name:       n.config.StreamListenerName,
		Durable:    n.config.StreamListenerName,
		AckWait:    ackWait,
		MaxDeliver: max(natsJetStreamMaxDeliveries, n.config.StreamMaxDeliveries),
	})
	if err != nil {
		return fmt.Errorf("error creating JetStream consumer: %v", err)
	}

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("context cancelled: %v", ctx.Err())
		default:
		}

		mc, err := consumer.Fetch(1)
		if err != nil {
			return fmt.Errorf("error reading JetStream message: %v", err)
		}

		for msg := range mc.Messages() {
			var wg sync.WaitGroup

			err := msg.InProgress()
			if err != nil {
				log.Errorf("Error marking message as in progress: %v", err)
			}

			wg.Add(1)
			go func(ctx context.Context) {
				defer wg.Done()

				var cancel context.CancelFunc
				if n.config.StreamListenerCallbackTimeout > 0 && n.config.StreamListenerCallbackTimeout < ackWait {
					ctx, cancel = context.WithTimeout(ctx, n.config.StreamListenerCallbackTimeout)
					defer cancel()
				} else {
					ctx, cancel = context.WithTimeout(ctx, ackWait)
					defer cancel()
				}

				// Mutating the outer error variable
				err = callback(ctx, msg.Data(), MessageExtra{
					Subject: msg.Subject(),
					ReplyTo: msg.Reply(),
					Headers: msg.Headers(),
				})
				if err != nil {
					log.Errorf("Error processing message by callback handler: %v", err)
				}
			}(ctx)

			wg.Wait()

			if err != nil {
				err = msg.Nak()
			} else {
				err = msg.Ack()
			}

			if err != nil {
				log.Errorf("Error acknowledging message: %v", err)
			}
		}
	}
}

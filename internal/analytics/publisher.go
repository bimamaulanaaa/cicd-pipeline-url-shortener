package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/model"
	"github.com/user/url_shortener/internal/tracing"
)

const queueName = "url_analytics"

// tracer scopes spans to this package so the publish and consume hops appear
// under the same producer/consumer pair in Tempo.
var tracer = otel.Tracer("github.com/user/url_shortener/internal/analytics")

// messagingAttrs returns the OTel messaging-semconv attrs shared by publisher
// and consumer so both ends of a click event share a consistent attribute set.
func messagingAttrs(op string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("messaging.system", "rabbitmq"),
		attribute.String("messaging.destination.name", queueName),
		attribute.String("messaging.destination.kind", "queue"),
		attribute.String("messaging.operation", op),
	}
}

type Publisher struct {
	conn    *amqp.Connection
	channel *amqp.Channel
}

func NewPublisher(amqpURL string) (*Publisher, error) {
	conn, err := amqp.Dial(amqpURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to RabbitMQ: %w", err)
	}

	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to open RabbitMQ channel: %w", err)
	}

	if err := declareQueue(ch); err != nil {
		ch.Close()
		conn.Close()
		return nil, err
	}

	return &Publisher{conn: conn, channel: ch}, nil
}

// Publish sends a click event to the broker. The supplied context bounds the
// publish; callers should derive one from their request span (with WithoutCancel)
// so the publish outlives the request but still chains for trace correlation.
func (p *Publisher) Publish(ctx context.Context, shortCode, ipAddress, userAgent string) (err error) {
	ctx, span := tracer.Start(ctx, "analytics.Publisher.Publish "+queueName,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(messagingAttrs("publish")...),
		trace.WithAttributes(attribute.String("short_code", shortCode)),
	)
	defer func() { tracing.EndSpan(span, err) }()

	event := model.AnalyticsEvent{
		ShortCode: shortCode,
		IPAddress: ipAddress,
		UserAgent: userAgent,
		ClickedAt: time.Now().UTC(),
	}

	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal analytics event: %w", err)
	}
	span.SetAttributes(attribute.Int("messaging.message.body.size", len(body)))

	err = p.channel.PublishWithContext(
		ctx,
		"",        // default exchange
		queueName, // routing key = queue name
		false,     // mandatory
		false,     // immediate
		amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Body:         body,
		},
	)
	return err
}

func (p *Publisher) Close() {
	if p.channel != nil {
		p.channel.Close()
	}
	if p.conn != nil {
		p.conn.Close()
	}
}

func declareQueue(ch *amqp.Channel) error {
	_, err := ch.QueueDeclare(
		queueName,
		true,  // durable
		false, // auto-delete
		false, // exclusive
		false, // no-wait
		nil,
	)
	if err != nil {
		return fmt.Errorf("failed to declare queue %q: %w", queueName, err)
	}
	return nil
}

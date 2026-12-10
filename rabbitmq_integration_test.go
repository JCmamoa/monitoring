package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestRabbitMQDurableReportDelivery(t *testing.T) {
	brokerURL := os.Getenv("TEST_AMQP_URL")
	if brokerURL == "" {
		t.Skip("TEST_AMQP_URL is not configured")
	}
	broker, err := ConnectBroker(brokerURL)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	randomID := make([]byte, 16)
	if _, err := rand.Read(randomID); err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(randomID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel, err := broker.conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	queueName := "reports.integration." + id
	if _, err := channel.QueueDeclare(queueName, true, false, true, false, nil); err != nil {
		t.Fatal(err)
	}
	routingKey := "integration." + id
	if err := channel.QueueBind(queueName, routingKey, reportExchange, false, nil); err != nil {
		t.Fatal(err)
	}
	deliveries, err := channel.Consume(
		queueName, "integration-"+id, false, true, false, false, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.publish(ctx, reportExchange, routingKey, amqp.Publishing{
		ContentType:  "text/plain",
		DeliveryMode: amqp.Persistent,
		MessageId:    id,
		Body:         []byte(id),
	}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatal("published report was not delivered before timeout")
		case delivery, ok := <-deliveries:
			if !ok {
				t.Fatal("RabbitMQ closed the delivery channel")
			}
			if string(delivery.Body) != id {
				t.Fatalf("got report ID %q, want %q", string(delivery.Body), id)
			}
			if delivery.DeliveryMode != 2 {
				t.Fatalf("delivery mode is %d, want persistent (2)", delivery.DeliveryMode)
			}
			if err := delivery.Ack(false); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
}

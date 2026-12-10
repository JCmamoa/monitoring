package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	reportExchange      = "reports"
	reportQueue         = "reports.process"
	reportRoutingKey    = "process"
	retryExchange       = "reports.retry"
	retryQueue          = "reports.process.retry"
	deadLetterExchange  = "reports.dead"
	deadLetterQueue     = "reports.dead"
	maxDeliveryAttempts = 5
)

type Broker struct {
	conn          *amqp.Connection
	publisher     *amqp.Channel
	confirmations chan amqp.Confirmation
	closed        chan *amqp.Error
	publishMu     sync.Mutex
}

func ConnectBroker(url string) (*Broker, error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return nil, fmt.Errorf("connect to RabbitMQ: %w", err)
	}
	channel, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("open RabbitMQ publisher channel: %w", err)
	}
	if err := declareTopology(channel); err != nil {
		_ = channel.Close()
		_ = conn.Close()
		return nil, err
	}
	if err := channel.Confirm(false); err != nil {
		_ = channel.Close()
		_ = conn.Close()
		return nil, fmt.Errorf("enable RabbitMQ publisher confirms: %w", err)
	}

	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	return &Broker{
		conn:          conn,
		publisher:     channel,
		confirmations: channel.NotifyPublish(make(chan amqp.Confirmation, 1)),
		closed:        closed,
	}, nil
}

func declareTopology(channel *amqp.Channel) error {
	if err := channel.ExchangeDeclare(
		reportExchange, "direct", true, false, false, false, nil,
	); err != nil {
		return fmt.Errorf("declare report exchange: %w", err)
	}
	if err := channel.ExchangeDeclare(
		retryExchange, "direct", true, false, false, false, nil,
	); err != nil {
		return fmt.Errorf("declare retry exchange: %w", err)
	}
	if err := channel.ExchangeDeclare(
		deadLetterExchange, "direct", true, false, false, false, nil,
	); err != nil {
		return fmt.Errorf("declare dead-letter exchange: %w", err)
	}

	if _, err := channel.QueueDeclare(
		reportQueue, true, false, false, false, amqp.Table{
			"x-dead-letter-exchange":    retryExchange,
			"x-dead-letter-routing-key": reportRoutingKey,
		},
	); err != nil {
		return fmt.Errorf("declare report queue: %w", err)
	}
	if _, err := channel.QueueDeclare(
		retryQueue, true, false, false, false, amqp.Table{
			"x-message-ttl":             int32(5000),
			"x-dead-letter-exchange":    reportExchange,
			"x-dead-letter-routing-key": reportRoutingKey,
		},
	); err != nil {
		return fmt.Errorf("declare retry queue: %w", err)
	}
	if _, err := channel.QueueDeclare(
		deadLetterQueue, true, false, false, false, nil,
	); err != nil {
		return fmt.Errorf("declare dead-letter queue: %w", err)
	}

	bindings := []struct {
		queue, exchange, key string
	}{
		{reportQueue, reportExchange, reportRoutingKey},
		{retryQueue, retryExchange, reportRoutingKey},
		{deadLetterQueue, deadLetterExchange, reportRoutingKey},
	}
	for _, binding := range bindings {
		if err := channel.QueueBind(
			binding.queue, binding.key, binding.exchange, false, nil,
		); err != nil {
			return fmt.Errorf("bind RabbitMQ queue %s: %w", binding.queue, err)
		}
	}
	return nil
}

func (b *Broker) Close() {
	if b.publisher != nil {
		_ = b.publisher.Close()
	}
	if b.conn != nil {
		_ = b.conn.Close()
	}
}

func (b *Broker) IsClosed() bool {
	return b == nil || b.conn == nil || b.conn.IsClosed()
}

func (b *Broker) Closed() <-chan *amqp.Error {
	return b.closed
}

func (b *Broker) publish(
	ctx context.Context,
	exchange string,
	key string,
	message amqp.Publishing,
) error {
	b.publishMu.Lock()
	defer b.publishMu.Unlock()

	if err := b.publisher.PublishWithContext(
		ctx, exchange, key, true, false, message,
	); err != nil {
		return err
	}
	select {
	case confirmation, ok := <-b.confirmations:
		if !ok {
			return errors.New("RabbitMQ publisher confirmation channel closed")
		}
		if !confirmation.Ack {
			return errors.New("RabbitMQ did not confirm message publication")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Broker) PublishReport(ctx context.Context, id string) error {
	return b.publish(ctx, reportExchange, reportRoutingKey, amqp.Publishing{
		ContentType:  "text/plain",
		DeliveryMode: amqp.Persistent,
		MessageId:    id,
		Body:         []byte(id),
	})
}

func (b *Broker) PublishRetry(ctx context.Context, delivery amqp.Delivery, attempts int) error {
	headers := copyHeaders(delivery.Headers)
	headers["x-attempt"] = int32(attempts)
	return b.publish(ctx, retryExchange, reportRoutingKey, amqp.Publishing{
		ContentType:  delivery.ContentType,
		DeliveryMode: amqp.Persistent,
		MessageId:    delivery.MessageId,
		Headers:      headers,
		Body:         delivery.Body,
	})
}

func (b *Broker) PublishDeadLetter(
	ctx context.Context,
	delivery amqp.Delivery,
	reason string,
) error {
	headers := copyHeaders(delivery.Headers)
	headers["x-failure-reason"] = reason
	return b.publish(ctx, deadLetterExchange, reportRoutingKey, amqp.Publishing{
		ContentType:  delivery.ContentType,
		DeliveryMode: amqp.Persistent,
		MessageId:    delivery.MessageId,
		Headers:      headers,
		Body:         delivery.Body,
	})
}

func copyHeaders(source amqp.Table) amqp.Table {
	copy := make(amqp.Table, len(source)+1)
	for key, value := range source {
		copy[key] = value
	}
	return copy
}

func deliveryAttempts(headers amqp.Table) int {
	switch value := headers["x-attempt"].(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	default:
		return 0
	}
}

func (b *Broker) RunWorker(ctx context.Context, app *App) error {
	channel, err := b.conn.Channel()
	if err != nil {
		return fmt.Errorf("open RabbitMQ consumer channel: %w", err)
	}
	defer channel.Close()
	if err := channel.Qos(10, 0, false); err != nil {
		return fmt.Errorf("configure RabbitMQ consumer prefetch: %w", err)
	}

	deliveries, err := channel.Consume(
		reportQueue, "", false, false, false, false, nil,
	)
	if err != nil {
		return fmt.Errorf("consume report queue: %w", err)
	}

	semaphore := make(chan struct{}, 10)
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case delivery, ok := <-deliveries:
			if !ok {
				return errors.New("RabbitMQ delivery channel closed")
			}
			select {
			case semaphore <- struct{}{}:
				workers.Add(1)
				go func(delivery amqp.Delivery) {
					defer workers.Done()
					defer func() { <-semaphore }()
					b.handleDelivery(ctx, app, delivery)
				}(delivery)
			case <-ctx.Done():
				_ = delivery.Nack(false, true)
				return nil
			}
		}
	}
}

func (b *Broker) handleDelivery(
	ctx context.Context,
	app *App,
	delivery amqp.Delivery,
) {
	id := string(delivery.Body)
	if !idRE.MatchString(id) {
		b.rejectPermanently(ctx, delivery, errors.New("invalid report id"))
		return
	}

	workCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err := app.ProcessReport(workCtx, id)
	cancel()
	if err == nil {
		if ackErr := delivery.Ack(false); ackErr != nil {
			slog.Error("acknowledge report failed", "report_id", id, "error", ackErr)
		}
		return
	}

	var permanent *PermanentError
	if errors.As(err, &permanent) {
		b.rejectPermanently(ctx, delivery, err)
		return
	}

	attempts := deliveryAttempts(delivery.Headers) + 1
	if recordErr := app.recordFailure(ctx, id, err, attempts >= maxDeliveryAttempts); recordErr != nil {
		slog.Error("record report failure failed", "report_id", id, "error", recordErr)
	}
	if attempts >= maxDeliveryAttempts {
		if publishErr := b.PublishDeadLetter(ctx, delivery, err.Error()); publishErr != nil {
			slog.Error("publish report to dead-letter queue failed", "report_id", id, "error", publishErr)
			_ = delivery.Nack(false, true)
			return
		}
		_ = delivery.Ack(false)
		return
	}
	if publishErr := b.PublishRetry(ctx, delivery, attempts); publishErr != nil {
		slog.Error("publish report retry failed", "report_id", id, "error", publishErr)
		_ = delivery.Nack(false, true)
		return
	}
	_ = delivery.Ack(false)
}

func (b *Broker) rejectPermanently(
	ctx context.Context,
	delivery amqp.Delivery,
	reason error,
) {
	if err := b.PublishDeadLetter(ctx, delivery, reason.Error()); err != nil {
		slog.Error("publish permanent failure to dead-letter queue failed", "error", err)
		_ = delivery.Nack(false, true)
		return
	}
	_ = delivery.Ack(false)
}

func (a *App) relayOutbox(ctx context.Context, broker *Broker) {
	for ctx.Err() == nil {
		workCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		published, err := a.publishOneOutbox(workCtx, broker)
		cancel()
		if err != nil {
			slog.Error("outbox publishing failed", "error", err)
			outboxPublish.WithLabelValues("failure").Inc()
			pause(ctx, time.Second)
			continue
		}
		if published {
			outboxPublish.WithLabelValues("success").Inc()
			continue
		}
		pause(ctx, 250*time.Millisecond)
	}
}

func (a *App) publishOneOutbox(
	ctx context.Context,
	broker *Broker,
) (bool, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var outboxID int64
	var reportID string
	err = tx.QueryRow(ctx, `
		SELECT id, report_id
		FROM report_outbox
		WHERE published_at IS NULL AND next_attempt_at <= now()
		ORDER BY id
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`).Scan(&outboxID, &reportID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if err := broker.PublishReport(ctx, reportID); err != nil {
		_, updateErr := tx.Exec(ctx, `
			UPDATE report_outbox
			SET attempts = attempts + 1,
			    last_error = $2,
			    next_attempt_at = now() + make_interval(
			        secs => LEAST(60, power(2, LEAST(attempts, 6)))::int
			    )
			WHERE id = $1
		`, outboxID, err.Error())
		if updateErr != nil {
			return false, updateErr
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return false, commitErr
		}
		return false, err
	}

	_, err = tx.Exec(ctx, `
		UPDATE report_outbox
		SET published_at = now(), attempts = attempts + 1, last_error = NULL
		WHERE id = $1
	`, outboxID)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func pause(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

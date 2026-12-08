package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	db "github.com/OMODON-ETEMI/distributed-payments-engine/cmd/database/gen"
	"github.com/OMODON-ETEMI/distributed-payments-engine/cmd/routes"
	"github.com/OMODON-ETEMI/distributed-payments-engine/internal/messaging/consumer"
	"github.com/OMODON-ETEMI/distributed-payments-engine/internal/outbox"
	"github.com/OMODON-ETEMI/distributed-payments-engine/internal/services"
	internal "github.com/OMODON-ETEMI/distributed-payments-engine/internal/utilities"
	"github.com/jackc/pgx/v5/pgtype"
)

func StartWebhookWorker(ctx context.Context, api *routes.ApiConfig) {
	WorkSignal := make(chan struct{}, 100)
	OutboxWorkSignal := make(chan struct{}, 100)

	// Start with exactly one worker for each task type
	go WebhookProcessor(ctx, WorkSignal, api)
	go OutboxEventProcessor(ctx, OutboxWorkSignal, api)

	go Listener(ctx, WorkSignal, OutboxWorkSignal, api)
	go retryAndReaperLoop(ctx, WorkSignal, OutboxWorkSignal, api)

	// Drain any pending/due rows left over from before startup
	select {
	case WorkSignal <- struct{}{}:
	default:
	}
	select {
	case OutboxWorkSignal <- struct{}{}:
	default:
	}
}

func retryAndReaperLoop(ctx context.Context, WorkSignal chan struct{}, OutboxWorkSignal chan struct{}, api *routes.ApiConfig) {
	retryTicker := time.NewTicker(2 * time.Second)
	reaperTicker := time.NewTicker(5 * time.Minute)
	defer retryTicker.Stop()
	defer reaperTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-retryTicker.C:
			select {
			case WorkSignal <- struct{}{}:
			default:
			}
			select {
			case OutboxWorkSignal <- struct{}{}:
			default:
			}
		case <-reaperTicker.C:
			if err := api.Db.Queries.ResetStuckIncomingWebhooks(ctx); err != nil {
				log.Printf("Failed to reset stuck incoming webhooks: %v", err)
			}
			if err := api.Db.Queries.ResetStuckOutboxEvent(ctx); err != nil {
				log.Printf("Failed to reset stuck outbox events: %v", err)
			}
		}
	}
}

func StartWithdrawalKafkWorker(ctx context.Context, api *routes.ApiConfig, consumer *consumer.KafkaConsumer) {
	topic := "withdrawal.webhook"

	if err := consumer.Subscribe(topic); err != nil {
		log.Fatalf("Failed to subscribe to Kafka topic: %v", err)
	}

	log.Printf("Kafka worker started: consuming topic %s", topic)

	for {
		msg, err := consumer.ConsumeMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Consumer poll error: %v", err)
			continue
		}

		if err := internal.ProcessWithdrawalMessage(ctx, api.Db.Queries, msg); err != nil {
			log.Printf("Failed to process message at offset %v: %v", msg.TopicPartition.Offset, err)
			continue
		}

		if err := consumer.CommitMessage(msg); err != nil {
			log.Printf("Failed to commit withdrawal message at offset %v: %v", msg.TopicPartition.Offset, err)
			continue
		}
		log.Printf("✓ Withdrawal message committed at offset %v", msg.TopicPartition.Offset)
	}
}

func StartDepositKafkaWorker(ctx context.Context, api *routes.ApiConfig, consumer *consumer.KafkaConsumer) {
	topic := "deposit.transfer"

	if err := consumer.Subscribe(topic); err != nil {
		log.Fatalf("Failed to subscribe to Kafka topic: %v", err)
	}

	log.Printf("Kafka worker started: consuming topic %s", topic)

	for {
		msg, err := consumer.ConsumeMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Consumer poll error: %v", err)
			continue
		}

		if err := internal.ProcessDepositMessage(ctx, api.Db.Queries, msg); err != nil {
			log.Printf("Failed to process message at offset %v: %v", msg.TopicPartition.Offset, err)
			continue
		}

		if err := consumer.CommitMessage(msg); err != nil {
			log.Printf("Failed to commit deposit message at offset %v: %v", msg.TopicPartition.Offset, err)
			continue
		}
		log.Printf("✓ Deposit message committed at offset %v", msg.TopicPartition.Offset)
	}
}

func WebhookProcessor(ctx context.Context, WorkSignal chan struct{}, api *routes.ApiConfig) {
	for range WorkSignal {
		for {
			webhook, err := api.Db.Queries.ListPendingIncomingWebhooks(ctx, 100)
			if err != nil {
				log.Printf("Worker failed to list pending webhooks: %v", err)
				time.Sleep(time.Second)
				break
			}
			if len(webhook) == 0 {
				break
			}
			var wg sync.WaitGroup
			sem := make(chan struct{}, 10)
			for _, w := range webhook {
				wg.Add(1)
				sem <- struct{}{}
				go func(w db.IncomingWebhook) {
					defer wg.Done()
					defer func() { <-sem }()

					var processingErr error

					if w.EventType.String == "withdrawal.webhook" {
						var webhookData internal.WebhookBody
						if err := json.Unmarshal(w.Payload, &webhookData); err != nil {
							processingErr = fmt.Errorf("decoding withdrawal webhook: %w", err)
						} else {
							processingErr = services.HandleWebhookLogic(ctx, webhookData, w, api.Db, api.Redis)
						}
					} else if w.EventType.String == "deposit.transfer" {
						_, processingErr = services.DepositLogic(ctx, w.Payload, api.Db, api.Redis)
					} else {
						processingErr = fmt.Errorf("unknown event type: %s", w.EventType.String)
					}

					// Handle status updates & exponential-backoff retries
					if processingErr != nil {
						log.Printf("Worker failed to process webhook %s (retry_count=%d): %v", w.ID, w.RetryCount, processingErr)
						_, updateErr := api.Db.Queries.MarkIncomingWebhookFailed(ctx, db.MarkIncomingWebhookFailedParams{
							ErrorMessage: pgtype.Text{String: processingErr.Error(), Valid: true},
							ID:           w.ID,
						})
						if updateErr != nil {
							log.Printf("CRITICAL: webhook %s failed with %v, AND failed to schedule retry: %v", w.ID, processingErr, updateErr)
						}
					} else {
						_, err := api.Db.Queries.UpdateIncomingWebhookStatus(ctx, db.UpdateIncomingWebhookStatusParams{
							Status: "success",
							ID:     w.ID,
						})
						if err != nil {
							log.Printf("CRITICAL: processed webhook %s but failed to mark success: %v", w.ID, err)
							var data struct {
								Amount        string `json:"amount"`
								Currency_code string `json:"currency_code"`
								Metadata      struct {
									Description       string `json:"description"`
									Provider          string `json:"provider"`
									CustomerID        string `json:"customer_id"`
									ClientReference   string `json:"client_reference"`
									ExternalReference string `json:"external_reference"`
								} `json:"data"`
							}
							if err := json.Unmarshal(w.Payload, &data); err != nil {
								log.Printf("failed to unmarshal payload: %v", err)
							}
							_, err := api.Db.Queries.AddReconciliationItem(ctx, db.AddReconciliationItemParams{
								ReconciliationBatchID: w.ID,
								ExternalReference:     w.ExternalEventID,
								CurrencyCode:          data.Currency_code,
								Amount: func() pgtype.Numeric {
									amount, err := internal.StringToNumeric(data.Amount)
									if err != nil {
										log.Printf("invalid amount %q: %v", data.Amount, err)
										return pgtype.Numeric{Valid: false}
									}
									return amount
								}(),
								Metadata: func() []byte {
									b, err := json.Marshal(data.Metadata)
									if err != nil {
										log.Printf("failed to marshal metadata: %v", err)
										return nil
									}
									return b
								}(),
							})
							if err != nil {
								log.Printf("CRITICAL: FAILED TO ADD TO RECONCILIATION: %v %v", w.ID, err)
							}
						}
					}
				}(w)
			}
			wg.Wait()
		}
	}
}

func OutboxEventProcessor(ctx context.Context, OutboxWorkSignal chan struct{}, api *routes.ApiConfig) {
	for range OutboxWorkSignal {
		for {
			events, err := api.Db.Queries.ListPendingOutboxEvents(ctx, 100)
			if err != nil {
				log.Printf("DB ERROR %v", err)
				time.Sleep(time.Second)
				break
			}
			if len(events) == 0 {
				break
			}
			var wg sync.WaitGroup
			sem := make(chan struct{}, 10)
			for _, e := range events {
				wg.Add(1)
				sem <- struct{}{}
				go func(e db.OutboxEvent) {
					defer wg.Done()
					defer func() { <-sem }()
					if err := outbox.OutboxEventKafka(ctx, e, api); err != nil {
						log.Printf("Outbox event %s failed (retry scheduled): %v", e.ID, err)
					}
				}(e)
			}
			wg.Wait()
		}
	}
}

func Listener(ctx context.Context, WorkSignal chan struct{}, OutboxWorkSignal chan struct{}, api *routes.ApiConfig) {
	conn, err := api.DbPool.Acquire(ctx)
	if err != nil {
		log.Printf("Failed to acquire connection: %v", err)
	}
	defer conn.Release()

	var secondWebhookStarted bool
	var secondOutboxStarted bool

	Channels := []string{"incoming_webhooks_inserted", "outbox_events_inserted"}
	for _, ch := range Channels {
		_, err = conn.Exec(ctx, fmt.Sprintf("LISTEN %s", ch))
		if err != nil {
			log.Printf("Error listening on channel: %v", err)
		}
		fmt.Println("workers is listening for incoming webhooks ....")
	}

	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Error waiting for notification: %v", err)
			continue
		}
		switch notification.Channel {
		case "incoming_webhooks_inserted":
			select {
			case WorkSignal <- struct{}{}:
				if len(WorkSignal) > 50 && !secondWebhookStarted {
					secondWebhookStarted = true
					fmt.Println("High traffic detected: Spinning up second Webhook worker")
					go WebhookProcessor(ctx, WorkSignal, api)
				}
			default:
			}
		case "outbox_events_inserted":
			select {
			case OutboxWorkSignal <- struct{}{}:
				if len(OutboxWorkSignal) > 50 && !secondOutboxStarted {
					secondOutboxStarted = true
					fmt.Println("High traffic detected: Spinning up second Outbox worker")
					go OutboxEventProcessor(ctx, OutboxWorkSignal, api)
				}
			default:
			}
		}
		if os.Getenv("LOG_LEVEL") == "debug" {
			fmt.Printf("Notification payload recived: %s\n", notification.Payload)
		}
	}
}

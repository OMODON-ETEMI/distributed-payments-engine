package services

import (
	"context"
	"fmt"

	"github.com/OMODON-ETEMI/distributed-payments-engine/cmd/database"
	db "github.com/OMODON-ETEMI/distributed-payments-engine/cmd/database/gen"
	repositry "github.com/OMODON-ETEMI/distributed-payments-engine/internal/repositry"
	internal "github.com/OMODON-ETEMI/distributed-payments-engine/internal/utilities"
	"github.com/redis/go-redis/v9"
)

func HandleWebhookLogic(ctx context.Context, data internal.WebhookBody, webhook db.IncomingWebhook, d *database.Db, rdb *redis.Client) error {
	switch data.Event {
	case "transfer.success":
		return repositry.HandleTransferSuccess(ctx, data.Data, d, rdb)
	case "transfer.failed", "transfer.reversed":
		return repositry.HandleTransferFailed(ctx, data.Data, d, rdb)
	default:
		return fmt.Errorf("unhandled event: %s", data.Event)
	}
}

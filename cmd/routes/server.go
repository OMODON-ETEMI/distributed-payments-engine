package routes

import (
	"os"

	"github.com/OMODON-ETEMI/distributed-payments-engine/cmd/database"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type MessageProducer interface {
	SendMessage(topic, key string, payload []byte) error
	Close()
}

type ApiConfig struct {
	Kafka_producer MessageProducer
	Db             *database.Db
	DbPool         *pgxpool.Pool
	Redis          *redis.Client
	Router         *PaymentRouter
}

func NewRedis() *redis.Client {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "redis:6379"
	}
	return redis.NewClient(&redis.Options{
		Addr: addr,
	})
}

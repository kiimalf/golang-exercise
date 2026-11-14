package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/hibiken/asynq"

	"latihan-fiber/app/model"
	"latihan-fiber/config"
	"latihan-fiber/database"
)

func main() {
	config.LoadEnv()
	outboxID := flag.Int64("outbox", 0, "ID outbox event")
	copies := flag.Int("copies", 5, "Jumlah salinan task yang dikirim")
	flag.Parse()

	if *outboxID <= 0 {
		log.Fatal("Parameter -outbox wajib diisi dengan ID yang valid")
	}

	ctx := context.Background()
	pool, err := database.NewPool(ctx)
	if err != nil {
		log.Fatalf("Gagal terhubung ke database: %v", err)
	}
	defer pool.Close()

	var event model.OutboxEvent
	err = pool.QueryRow(ctx,
		`SELECT id, event_type, payload, created_at FROM outbox WHERE id = $1`, *outboxID).
		Scan(&event.ID, &event.EventType, &event.Payload, &event.CreatedAt)
	if err != nil {
		log.Fatalf("Mengambil outbox %d: %v", *outboxID, err)
	}

	client := asynq.NewClient(config.RedisOpt())
	defer client.Close()

	job := model.NotificationJob{
		OutboxID:  event.ID,
		EventType: event.EventType,
		Payload:   event.Payload,
	}
	payload, err := json.Marshal(job)
	if err != nil {
		log.Fatalf("Menyusun payload: %v", err)
	}

	for i := 1; i <= *copies; i++ {
		task := asynq.NewTask(model.TaskSendNotification, payload,
			asynq.Queue(model.QueueNotifications),
			asynq.MaxRetry(5),
			asynq.Timeout(30*time.Second),
			asynq.Retention(24*time.Hour),
		)
		info, err := client.EnqueueContext(ctx, task)
		if err != nil {
			log.Fatalf("Gagal enqueue salinan ke-%d: %v", i, err)
		}
		fmt.Printf("Salinan %d terkirim ke Redis: task_id=%s queue=%s\n", i, info.ID, info.Queue)
	}
	fmt.Printf("Sukses mengirim %d salinan task untuk outbox ID %d ke Redis.\n", *copies, *outboxID)
}

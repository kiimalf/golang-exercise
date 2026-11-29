package main

import (
	"context"
	"flag"
	"latihan-fiber/app/repository"
	"latihan-fiber/app/service"
	"latihan-fiber/config"
	"latihan-fiber/database"
	_ "latihan-fiber/docs"
	"latihan-fiber/helper"
	"latihan-fiber/route"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
)

const minSecretLength = 32

// @title 							API KRS Praktikum Backend Lanjut
// @version 						1.0
// @description 					API pendaftaran kelas (KRS), ulasan kelas, dan notifikasi.
// @description 					Seluruh endpoint selain /auth memerlukan access token.
// @BasePath 						/api/v1
// @securityDefinitions.apikey 		BearerAuth
// @in 								header
// @name 							Authorization
// @description 					Isi dengan: Bearer <access_token>
func main() {
	config.LoadEnv()
	logger := config.NewLogger()

	role := flag.String("role", config.GetEnv("APP_ROLE", "all"), "api | worker | all")
	flag.Parse()
	runAPI := *role == "api" || *role == "all"
	runWorker := *role == "worker" || *role == "all"
	if !runAPI && !runWorker {
		logger.Error("Role tidak dikenal", slog.String("role", *role))
		os.Exit(1)
	}

	pool, err := database.NewPool(context.Background())
	if err != nil {
		logger.Error("Gagal terhubung ke database", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var app *fiber.App
	if runAPI {
		app = startAPI(logger, pool)
		if app == nil {
			os.Exit(1)
		}
	}

	var stopWorker func()
	if runWorker {
		stopWorker = startWorker(ctx, logger, pool)
		if stopWorker == nil {
			os.Exit(1)
		}
	}

	logger.Info("Aplikasi berjalan", slog.String("role", *role))
	<-ctx.Done()

	if app != nil {
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			logger.Error("Shutdown HTTP tidak rapi", slog.String("error", err.Error()))
		}
	}
	if stopWorker != nil {
		stopWorker()
	}
	logger.Info("Aplikasi berhenti dengan rapi")
}

func startAPI(logger *slog.Logger, pool *pgxpool.Pool) *fiber.App {
	jwtSecret := config.GetEnv("JWT_SECRET", "")
	if len(jwtSecret) < minSecretLength {
		logger.Error("JWT_SECRET tidak diisi atau terlalu pendek",
			slog.Int("minimal_karakter", minSecretLength))
		return nil
	}

	mongoClient, err := database.NewMongoClient(context.Background())
	if err != nil {
		logger.Error("Gagal terhubung ke MongoDB", slog.String("error", err.Error()))
		return nil
	}
	mongoDB := mongoClient.Database(config.GetEnv("MONGO_DATABASE", "latihan_fiber"))

	userRepository := repository.NewUserRepository(pool)
	tokenRepository := repository.NewTokenRepository(pool)
	roleRepository := repository.NewRoleRepository(pool)
	courseRepository := repository.NewCourseRepository(pool)
	outboxRepository := repository.NewOutboxRepository(pool)
	notificationRepository := repository.NewNotificationRepository(pool)
	txManager := repository.NewTxManager(pool)
	reviewRepository := repository.NewReviewRepository(mongoDB)

	if err := reviewRepository.EnsureIndexes(context.Background()); err != nil {
		logger.Error("Gagal membuat index MongoDB", slog.String("error", err.Error()))
		return nil
	}

	rawPermissions, err := roleRepository.LoadPermissions(context.Background())
	if err != nil {
		logger.Error("Gagal memuat permission", slog.String("error", err.Error()))
		return nil
	}

	permissions := helper.NewPermissionSet(rawPermissions)

	jwtManager := helper.NewJWTManager(
		jwtSecret,
		config.GetEnv("JWT_ISSUER", "latihan_fiber"),
		time.Duration(config.GetEnvInt("JWT_ACCESS_TTL_MINUTES", 15))*time.Minute,
	)

	inspector := asynq.NewInspector(config.RedisOpt())

	app := config.NewApp(logger, route.Dependencies{
		EnableSwagger: config.GetEnv("SWAGGER_ENABLED", "false") == "true",
		Pool:          pool,
		Mongo:         mongoClient,
		JWT:           jwtManager,
		Permissions:   permissions,
		UserService:   service.NewUserService(userRepository, permissions),
		AuthService: service.NewAuthService(
			userRepository, tokenRepository, jwtManager, permissions,
			time.Duration(config.GetEnvInt("JWT_REFRESH_TTL_DAYS", 7))*24*time.Hour,
		),
		CourseService: service.NewCourseService(courseRepository, outboxRepository, txManager),
		ReviewService: service.NewReviewService(reviewRepository, courseRepository, permissions),
		NotificationService: service.NewNotificationService(
			notificationRepository, outboxRepository, inspector,
		),
	})

	port := config.GetEnv("APP_PORT", "3000")
	go func() {
		if err := app.Listen(":" + port); err != nil {
			logger.Error("Server berhenti", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}()
	logger.Info("HTTP berjalan", slog.String("port", port))
	return app
}

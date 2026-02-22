package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Server        ServerConfig
	Postgres      PostgresConfig
	Redis         RedisConfig
	Auth          AuthConfig
	RateLimit     RateLimitConfig
	Cache         CacheConfig
	AutoMigrate   bool
	MigrationFile string
}

type ServerConfig struct {
	Addr            string
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	ShutdownTimeout time.Duration
}

type PostgresConfig struct {
	DSN             string
	MinConns        int32
	MaxConns        int32
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

type RedisConfig struct {
	Addr         string
	Password     string
	DB           int
	PoolSize     int
	MinIdleConns int
}

type AuthConfig struct {
	JWTSecret string
	TokenTTL  time.Duration
}

type RateLimitConfig struct {
	Requests int
	Window   time.Duration
}

type CacheConfig struct {
	OrderTTL time.Duration
}

func Load() (Config, error) {
	minConns, err := getEnvInt("PG_MIN_CONNS", 4)
	if err != nil {
		return Config{}, err
	}
	maxConns, err := getEnvInt("PG_MAX_CONNS", 32)
	if err != nil {
		return Config{}, err
	}
	maxConnLifetime, err := getEnvDuration("PG_MAX_CONN_LIFETIME", 45*time.Minute)
	if err != nil {
		return Config{}, err
	}
	maxConnIdleTime, err := getEnvDuration("PG_MAX_CONN_IDLE_TIME", 15*time.Minute)
	if err != nil {
		return Config{}, err
	}

	redisDB, err := getEnvInt("REDIS_DB", 0)
	if err != nil {
		return Config{}, err
	}
	redisPoolSize, err := getEnvInt("REDIS_POOL_SIZE", 64)
	if err != nil {
		return Config{}, err
	}
	redisMinIdle, err := getEnvInt("REDIS_MIN_IDLE_CONNS", 8)
	if err != nil {
		return Config{}, err
	}

	tokenTTL, err := getEnvDuration("AUTH_TOKEN_TTL", 24*time.Hour)
	if err != nil {
		return Config{}, err
	}

	rateLimitRequests, err := getEnvInt("RATE_LIMIT_REQUESTS", 120)
	if err != nil {
		return Config{}, err
	}
	rateLimitWindow, err := getEnvDuration("RATE_LIMIT_WINDOW", time.Second)
	if err != nil {
		return Config{}, err
	}

	cacheTTL, err := getEnvDuration("ORDER_CACHE_TTL", 30*time.Second)
	if err != nil {
		return Config{}, err
	}

	readTimeout, err := getEnvDuration("SERVER_READ_TIMEOUT", 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	writeTimeout, err := getEnvDuration("SERVER_WRITE_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	idleTimeout, err := getEnvDuration("SERVER_IDLE_TIMEOUT", 60*time.Second)
	if err != nil {
		return Config{}, err
	}
	shutdownTimeout, err := getEnvDuration("SERVER_SHUTDOWN_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}

	autoMigrate, err := getEnvBool("AUTO_MIGRATE", true)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Server: ServerConfig{
			Addr:            getEnv("SERVER_ADDR", ":8080"),
			ReadTimeout:     readTimeout,
			WriteTimeout:    writeTimeout,
			IdleTimeout:     idleTimeout,
			ShutdownTimeout: shutdownTimeout,
		},
		Postgres: PostgresConfig{
			DSN:             getEnv("POSTGRES_DSN", "postgres://orders:orders@localhost:5433/orders?sslmode=disable"),
			MinConns:        int32(minConns),
			MaxConns:        int32(maxConns),
			MaxConnLifetime: maxConnLifetime,
			MaxConnIdleTime: maxConnIdleTime,
		},
		Redis: RedisConfig{
			Addr:         getEnv("REDIS_ADDR", "localhost:6379"),
			Password:     os.Getenv("REDIS_PASSWORD"),
			DB:           redisDB,
			PoolSize:     redisPoolSize,
			MinIdleConns: redisMinIdle,
		},
		Auth: AuthConfig{
			JWTSecret: getEnv("AUTH_JWT_SECRET", "change-me-in-prod"),
			TokenTTL:  tokenTTL,
		},
		RateLimit: RateLimitConfig{
			Requests: rateLimitRequests,
			Window:   rateLimitWindow,
		},
		Cache: CacheConfig{
			OrderTTL: cacheTTL,
		},
		AutoMigrate:   autoMigrate,
		MigrationFile: getEnv("MIGRATION_FILE", "migrations/001_init.sql"),
	}

	if cfg.Auth.JWTSecret == "" {
		return Config{}, fmt.Errorf("AUTH_JWT_SECRET cannot be empty")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) (int, error) {
	val := getEnv(key, strconv.Itoa(fallback))
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid int %q: %w", key, val, err)
	}
	return parsed, nil
}

func getEnvDuration(key string, fallback time.Duration) (time.Duration, error) {
	val := getEnv(key, fallback.String())
	parsed, err := time.ParseDuration(val)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q: %w", key, val, err)
	}
	return parsed, nil
}

func getEnvBool(key string, fallback bool) (bool, error) {
	val := getEnv(key, strconv.FormatBool(fallback))
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return false, fmt.Errorf("%s: invalid bool %q: %w", key, val, err)
	}
	return parsed, nil
}

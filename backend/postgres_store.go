package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/rds/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type postgresStore struct {
	pool *pgxpool.Pool
}

type databaseConfig struct {
	URL         string
	Host        string
	Port        string
	Name        string
	User        string
	Region      string
	SSLRootCert string
}

func (c databaseConfig) poolConfig(ctx context.Context) (*pgxpool.Config, error) {
	if strings.TrimSpace(c.URL) != "" {
		return pgxpool.ParseConfig(c.URL)
	}

	for name, value := range map[string]string{
		"DB_HOST":          c.Host,
		"DB_PORT":          c.Port,
		"DB_NAME":          c.Name,
		"DB_USER":          c.User,
		"AWS_REGION":       c.Region,
		"DB_SSL_ROOT_CERT": c.SSLRootCert,
	} {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%s is required for RDS IAM authentication", name)
		}
	}

	endpoint := net.JoinHostPort(c.Host, c.Port)
	connectionURL := &url.URL{
		Scheme: "postgresql",
		User:   url.User(c.User),
		Host:   endpoint,
		Path:   "/" + c.Name,
	}
	query := connectionURL.Query()
	query.Set("sslmode", "verify-full")
	query.Set("sslrootcert", c.SSLRootCert)
	connectionURL.RawQuery = query.Encode()

	poolConfig, err := pgxpool.ParseConfig(connectionURL.String())
	if err != nil {
		return nil, fmt.Errorf("parse RDS connection config: %w", err)
	}

	awsConfig, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(c.Region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config for RDS IAM authentication: %w", err)
	}
	poolConfig.BeforeConnect = func(connectContext context.Context, connectConfig *pgx.ConnConfig) error {
		token, err := auth.BuildAuthToken(
			connectContext,
			endpoint,
			c.Region,
			c.User,
			awsConfig.Credentials,
		)
		if err != nil {
			return fmt.Errorf("build RDS IAM authentication token: %w", err)
		}
		connectConfig.Password = token
		return nil
	}

	return poolConfig, nil
}

func newPostgresStore(ctx context.Context, config databaseConfig) (*postgresStore, error) {
	poolConfig, err := config.poolConfig(ctx)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	store := &postgresStore{pool: pool}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	if err := store.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}

	return store, nil
}

func (s *postgresStore) migrate(ctx context.Context) error {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		migration, err := migrationFiles.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		if _, err := s.pool.Exec(ctx, string(migration)); err != nil {
			return fmt.Errorf("apply migration %s: %w", entry.Name(), err)
		}
	}

	return nil
}

func (s *postgresStore) save(ctx context.Context, request saveUserRequest) (userProfile, bool, error) {
	id, err := newID()
	if err != nil {
		return userProfile{}, false, fmt.Errorf("create user ID: %w", err)
	}

	const query = `
		INSERT INTO github_users (
			id, github_username, name, bio, avatar_url, profile_url,
			company, location, blog, email, status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'succeeded')
		RETURNING id, github_username, name, bio, avatar_url, profile_url,
			company, location, blog, email, status, error_message, created_at, updated_at
	`

	var user userProfile
	err = s.pool.QueryRow(
		ctx,
		query,
		id,
		request.GitHubUsername,
		request.Name,
		request.Bio,
		request.AvatarURL,
		request.ProfileURL,
		request.Company,
		request.Location,
		request.Blog,
		request.Email,
	).Scan(
		&user.ID,
		&user.GitHubUsername,
		&user.Name,
		&user.Bio,
		&user.AvatarURL,
		&user.ProfileURL,
		&user.Company,
		&user.Location,
		&user.Blog,
		&user.Email,
		&user.Status,
		&user.ErrorMessage,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		return userProfile{}, false, fmt.Errorf("save user: %w", err)
	}

	return user, true, nil
}

func (s *postgresStore) createQuery(ctx context.Context, username string) (userProfile, error) {
	id, err := newID()
	if err != nil {
		return userProfile{}, fmt.Errorf("create query ID: %w", err)
	}
	const query = `
		INSERT INTO github_users (id, github_username, status)
		VALUES ($1, $2, 'pending')
		RETURNING id, github_username, name, bio, avatar_url, profile_url,
			company, location, blog, email, status, error_message, created_at, updated_at
	`
	var user userProfile
	err = s.pool.QueryRow(ctx, query, id, username).Scan(
		&user.ID, &user.GitHubUsername, &user.Name, &user.Bio, &user.AvatarURL,
		&user.ProfileURL, &user.Company, &user.Location, &user.Blog, &user.Email,
		&user.Status, &user.ErrorMessage, &user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		return userProfile{}, fmt.Errorf("create query: %w", err)
	}
	return user, nil
}

func (s *postgresStore) startQuery(ctx context.Context, id string) (bool, error) {
	result, err := s.pool.Exec(ctx, `
		UPDATE github_users SET status = 'processing', error_message = '', updated_at = NOW()
		WHERE id = $1 AND (
			status = 'pending' OR (status = 'processing' AND updated_at < NOW() - INTERVAL '55 seconds')
		)
	`, id)
	if err != nil {
		return false, fmt.Errorf("start query: %w", err)
	}
	return result.RowsAffected() > 0, nil
}

func (s *postgresStore) completeQuery(ctx context.Context, id string, request saveUserRequest) error {
	result, err := s.pool.Exec(ctx, `
		UPDATE github_users SET github_username = $2, name = $3, bio = $4,
			avatar_url = $5, profile_url = $6, company = $7, location = $8,
			blog = $9, email = $10, status = 'succeeded', error_message = '', updated_at = NOW()
		WHERE id = $1
	`, id, request.GitHubUsername, request.Name, request.Bio, request.AvatarURL,
		request.ProfileURL, request.Company, request.Location, request.Blog, request.Email)
	if err != nil {
		return fmt.Errorf("complete query: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("query task %s does not exist", id)
	}
	return nil
}

func (s *postgresStore) failQuery(ctx context.Context, id, message string, final bool) error {
	status := "pending"
	if final {
		status = "failed"
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE github_users SET status = $2, error_message = $3, updated_at = NOW()
		WHERE id = $1 AND status <> 'succeeded'
	`, id, status, message)
	if err != nil {
		return fmt.Errorf("fail query: %w", err)
	}
	return nil
}

func (s *postgresStore) list(ctx context.Context) ([]userProfile, error) {
	const query = `
		SELECT id, github_username, name, bio, avatar_url, profile_url,
			company, location, blog, email, status, error_message, created_at, updated_at
		FROM github_users
		ORDER BY created_at DESC, id DESC
	`

	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query users: %w", err)
	}
	defer rows.Close()

	users := make([]userProfile, 0)
	for rows.Next() {
		var user userProfile
		if err := rows.Scan(
			&user.ID,
			&user.GitHubUsername,
			&user.Name,
			&user.Bio,
			&user.AvatarURL,
			&user.ProfileURL,
			&user.Company,
			&user.Location,
			&user.Blog,
			&user.Email,
			&user.Status,
			&user.ErrorMessage,
			&user.CreatedAt,
			&user.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}

	return users, nil
}

func (s *postgresStore) update(ctx context.Context, id string, request saveUserRequest) (userProfile, bool, error) {
	const query = `
		UPDATE github_users SET
			github_username = $2, name = $3, bio = $4, avatar_url = $5,
			profile_url = $6, company = $7, location = $8, blog = $9,
			email = $10, status = 'succeeded', error_message = '', updated_at = NOW()
		WHERE id = $1
		RETURNING id, github_username, name, bio, avatar_url, profile_url,
			company, location, blog, email, status, error_message, created_at, updated_at
	`
	var user userProfile
	err := s.pool.QueryRow(ctx, query, id, request.GitHubUsername, request.Name, request.Bio,
		request.AvatarURL, request.ProfileURL, request.Company, request.Location,
		request.Blog, request.Email).Scan(
		&user.ID, &user.GitHubUsername, &user.Name, &user.Bio, &user.AvatarURL,
		&user.ProfileURL, &user.Company, &user.Location, &user.Blog, &user.Email,
		&user.Status, &user.ErrorMessage,
		&user.CreatedAt, &user.UpdatedAt,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return userProfile{}, false, nil
		}
		return userProfile{}, false, fmt.Errorf("update user: %w", err)
	}
	return user, true, nil
}

func (s *postgresStore) delete(ctx context.Context, id string) (bool, error) {
	result, err := s.pool.Exec(ctx, "DELETE FROM github_users WHERE id = $1", id)
	if err != nil {
		return false, fmt.Errorf("delete user: %w", err)
	}
	return result.RowsAffected() > 0, nil
}

func (s *postgresStore) ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *postgresStore) close() {
	s.pool.Close()
}

func newID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

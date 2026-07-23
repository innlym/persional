package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

const maxRequestBody = 1 << 20

var githubUsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?$`)

type userProfile struct {
	ID             string    `json:"id"`
	GitHubUsername string    `json:"github_username"`
	Name           string    `json:"name"`
	Bio            string    `json:"bio"`
	AvatarURL      string    `json:"avatar_url"`
	ProfileURL     string    `json:"profile_url"`
	Company        string    `json:"company"`
	Location       string    `json:"location"`
	Blog           string    `json:"blog"`
	Email          string    `json:"email"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type saveUserRequest struct {
	GitHubUsername string `json:"github_username"`
	Name           string `json:"name"`
	Bio            string `json:"bio"`
	AvatarURL      string `json:"avatar_url"`
	ProfileURL     string `json:"profile_url"`
	Company        string `json:"company"`
	Location       string `json:"location"`
	Blog           string `json:"blog"`
	Email          string `json:"email"`
}

type userStore interface {
	save(context.Context, saveUserRequest) (userProfile, bool, error)
	list(context.Context) ([]userProfile, error)
	update(context.Context, string, saveUserRequest) (userProfile, bool, error)
	delete(context.Context, string) (bool, error)
	ping(context.Context) error
}

type api struct {
	store         userStore
	github        githubLookup
	allowedOrigin string
}

func (a *api) routes() *gin.Engine {
	router := gin.New()
	router.Use(a.middleware(), gin.Recovery())
	router.GET("/health", a.health)
	router.POST("/api/github/profile", a.lookupGitHubUser)

	users := router.Group("/api/users")
	users.GET("", a.listUsers)
	users.POST("", a.saveUser)
	users.PUT("/:id", a.updateUser)
	users.DELETE("/:id", a.deleteUser)

	return router
}

func (a *api) lookupGitHubUser(c *gin.Context) {
	var request struct {
		Username string `json:"username"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBody)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(c, http.StatusBadRequest, "请求体必须是有效的 JSON："+decodeErrorMessage(err))
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(c, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
		return
	}

	username := strings.TrimSpace(request.Username)
	if !githubUsernamePattern.MatchString(username) {
		writeError(c, http.StatusBadRequest, "请输入有效的 GitHub 用户名")
		return
	}
	if a.github == nil {
		slog.Error("GitHub 查询服务未配置")
		writeError(c, http.StatusInternalServerError, "GitHub 查询服务未配置")
		return
	}

	github, err := a.github.lookup(c.Request.Context(), username)
	if err != nil {
		var apiError *githubAPIError
		if errors.As(err, &apiError) {
			switch apiError.StatusCode {
			case http.StatusNotFound:
				writeError(c, http.StatusNotFound, "未找到该 GitHub 用户")
			case http.StatusUnauthorized:
				slog.Error("GitHub Access Token 无效或已过期")
				writeError(c, http.StatusBadGateway, "服务端 GitHub Access Token 无效或已过期")
			case http.StatusForbidden:
				writeError(c, http.StatusForbidden, "GitHub API 请求受限，请稍后重试")
			default:
				slog.Error("GitHub API 查询失败", "status", apiError.StatusCode)
				writeError(c, http.StatusBadGateway, fmt.Sprintf("GitHub 查询失败（%d）", apiError.StatusCode))
			}
			return
		}

		slog.Error("GitHub 查询失败", "error", err)
		writeError(c, http.StatusBadGateway, "GitHub 服务暂时不可用，请稍后重试")
		return
	}

	saveRequest := github.saveRequest()
	saveRequest.trimFields()
	if message := saveRequest.validate(); message != "" {
		slog.Error("GitHub 返回了无效的用户资料", "validation_error", message)
		writeError(c, http.StatusBadGateway, "GitHub 返回了无效的账户信息")
		return
	}

	saved, created, err := a.store.save(c.Request.Context(), saveRequest)
	if err != nil {
		slog.Error("保存 GitHub 用户失败", "error", err)
		writeError(c, http.StatusInternalServerError, "保存用户失败")
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"github": github, "saved": saved})
}

func (a *api) updateUser(c *gin.Context) {
	request, ok := decodeUserRequest(c)
	if !ok {
		return
	}
	user, found, err := a.store.update(c.Request.Context(), c.Param("id"), request)
	if err != nil {
		slog.Error("更新用户失败", "error", err)
		writeError(c, http.StatusInternalServerError, "更新用户失败")
		return
	}
	if !found {
		writeError(c, http.StatusNotFound, "记录不存在")
		return
	}
	c.JSON(http.StatusOK, user)
}

func (a *api) deleteUser(c *gin.Context) {
	deleted, err := a.store.delete(c.Request.Context(), c.Param("id"))
	if err != nil {
		slog.Error("删除用户失败", "error", err)
		writeError(c, http.StatusInternalServerError, "删除用户失败")
		return
	}
	if !deleted {
		writeError(c, http.StatusNotFound, "记录不存在")
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *api) health(c *gin.Context) {
	healthContext, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if err := a.store.ping(healthContext); err != nil {
		slog.Error("数据库健康检查失败", "error", err)
		writeError(c, http.StatusServiceUnavailable, "数据库不可用")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (a *api) saveUser(c *gin.Context) {
	request, ok := decodeUserRequest(c)
	if !ok {
		return
	}

	user, created, err := a.store.save(c.Request.Context(), request)
	if err != nil {
		slog.Error("保存用户失败", "error", err)
		writeError(c, http.StatusInternalServerError, "保存用户失败")
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, user)
}

func decodeUserRequest(c *gin.Context) (saveUserRequest, bool) {
	var request saveUserRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBody)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(c, http.StatusBadRequest, "请求体必须是有效的 JSON："+decodeErrorMessage(err))
		return saveUserRequest{}, false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(c, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
		return saveUserRequest{}, false
	}

	request.trimFields()
	if message := request.validate(); message != "" {
		writeError(c, http.StatusBadRequest, message)
		return saveUserRequest{}, false
	}
	return request, true
}

func (a *api) listUsers(c *gin.Context) {
	users, err := a.store.list(c.Request.Context())
	if err != nil {
		slog.Error("查询用户列表失败", "error", err)
		writeError(c, http.StatusInternalServerError, "查询用户列表失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"users": users,
	})
}

func (a *api) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", a.allowedOrigin)
		c.Header("Access-Control-Allow-Headers", "Content-Type")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("X-Content-Type-Options", "nosniff")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		startedAt := time.Now()
		c.Next()
		slog.Info(
			"请求完成",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration", time.Since(startedAt),
		)
	}
}

func (r *saveUserRequest) trimFields() {
	r.GitHubUsername = strings.TrimSpace(r.GitHubUsername)
	r.Name = strings.TrimSpace(r.Name)
	r.Bio = strings.TrimSpace(r.Bio)
	r.AvatarURL = strings.TrimSpace(r.AvatarURL)
	r.ProfileURL = strings.TrimSpace(r.ProfileURL)
	r.Company = strings.TrimSpace(r.Company)
	r.Location = strings.TrimSpace(r.Location)
	r.Blog = strings.TrimSpace(r.Blog)
	r.Email = strings.TrimSpace(r.Email)
}

func (r saveUserRequest) validate() string {
	if !githubUsernamePattern.MatchString(r.GitHubUsername) {
		return "github_username 不是有效的 GitHub 用户名"
	}
	if len(r.Name) > 100 || len(r.Bio) > 500 || len(r.Company) > 100 || len(r.Location) > 100 || len(r.Email) > 254 {
		return "字段内容超过允许的长度"
	}
	for name, value := range map[string]string{
		"avatar_url":  r.AvatarURL,
		"profile_url": r.ProfileURL,
		"blog":        r.Blog,
	} {
		if value != "" && !validHTTPURL(value) {
			return name + " 必须是有效的 HTTP 或 HTTPS URL"
		}
	}
	return ""
}

func validHTTPURL(value string) bool {
	parsed, err := url.ParseRequestURI(value)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func decodeErrorMessage(err error) string {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		return "请求体不能超过 1 MB"
	}
	if errors.Is(err, io.EOF) {
		return "请求体不能为空"
	}
	return err.Error()
}

func writeError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

func envOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func databaseConfigFromEnv() databaseConfig {
	if databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); databaseURL != "" {
		return databaseConfig{URL: databaseURL}
	}
	if databaseHost := strings.TrimSpace(os.Getenv("DB_HOST")); databaseHost != "" {
		return databaseConfig{
			Host:        databaseHost,
			Port:        envOrDefault("DB_PORT", "5432"),
			Name:        strings.TrimSpace(os.Getenv("DB_NAME")),
			User:        strings.TrimSpace(os.Getenv("DB_USER")),
			Region:      envOrDefault("AWS_REGION", os.Getenv("AWS_DEFAULT_REGION")),
			SSLRootCert: envOrDefault("DB_SSL_ROOT_CERT", "/etc/ssl/certs/aws-rds-global-bundle.pem"),
		}
	}
	return databaseConfig{URL: "postgres://personal_page:personal_page@localhost:5432/personal_page?sslmode=disable"}
}

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("加载 .env 文件失败", "error", err)
	}

	address := envOrDefault("ADDRESS", ":8080")
	allowedOrigin := envOrDefault("CORS_ALLOWED_ORIGIN", "*")

	startupContext, cancelStartup := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelStartup()
	store, err := newPostgresStore(startupContext, databaseConfigFromEnv())
	if err != nil {
		slog.Error("初始化 PostgreSQL 存储失败", "error", err)
		os.Exit(1)
	}
	defer store.close()

	tokenProvider, err := newGitHubTokenProvider(startupContext)
	if err != nil {
		slog.Error("初始化 GitHub Token 读取失败", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              address,
		Handler:           (&api{store: store, github: newGitHubHTTPClient(tokenProvider), allowedOrigin: allowedOrigin}).routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	shutdownSignal, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-shutdownSignal.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			slog.Error("关闭服务器失败", "error", err)
		}
	}()

	slog.Info("服务器已启动", "address", address)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("服务器运行失败", "error", err)
		os.Exit(1)
	}
}
